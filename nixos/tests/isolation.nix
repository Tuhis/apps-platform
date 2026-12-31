# Boots the VM's real modules beside a private host and an "internet" host, and
# tries what a hostile app would try. Every refusal is paired with the same
# request succeeding from somewhere it should, so a test that merely can't
# connect doesn't pass.
{ pkgs, lib, ... }:
let
  # Outside every range the firewall treats as private.
  internet = "203.0.113.10";

  web = port: text: {
    listen = [
      {
        addr = "0.0.0.0";
        inherit port;
      }
    ];
    locations."/".return = "200 '${text}'";
    # Fills several packets.
    locations."/large".root = pkgs.writeTextDir "large" (lib.concatStrings (lib.replicate 1000 text));
  };
  webServer = text: {
    services.nginx = {
      enable = true;
      virtualHosts = {
        a = web 80 text;
        b = web 8000 text;
      };
    };
    networking.firewall.enable = false;
  };

  probe = pkgs.dockerTools.buildImage {
    name = "probe";
    tag = "latest";
    copyToRoot = [ pkgs.busybox ];
    config.Cmd = [
      "/bin/httpd"
      "-f"
      "-p"
      "8080"
    ];
  };
in
{
  name = "isolation";

  nodes.vm =
    { config, ... }:
    {
      imports = [
        ../modules/base.nix
        ../modules/disks.nix
        ../modules/firewall.nix
        ../modules/containers.nix
        ../modules/metrics.nix
      ];
      # It also panics the machine whenever a container hits its memory limit,
      # which is what one test does on purpose. The real VM doesn't.
      boot.kernel.sysctl."vm.panic_on_oom" = lib.mkForce 0;
      # The test driver wants the serial console for itself.
      systemd.services."serial-getty@ttyS0".enable = lib.mkForce false;
      virtualisation = {
        memorySize = 3072;
        cores = 4;
        emptyDiskImages = [
          {
            size = 4096;
            driveConfig.deviceExtraOpts.serial = "data";
          }
          {
            size = 2048;
            driveConfig.deviceExtraOpts.serial = "appdata";
          }
        ];
        # The test driver replaces fileSystems; put the real ones back.
        fileSystems = {
          inherit ((import ../modules/disks.nix { inherit pkgs; }).fileSystems) "/data" "/appdata";
        };
      };
      networking.interfaces.eth1.ipv4 = {
        addresses = [
          {
            address = "203.0.113.1";
            prefixLength = 24;
          }
        ];
        routes = [
          {
            address = "1.1.1.1";
            prefixLength = 32;
            via = internet;
          }
          {
            address = "8.8.8.8";
            prefixLength = 32;
            via = internet;
          }
        ];
      };
    };

  # Stands for the cluster, the nodes and the LAN.
  nodes.lan = webServer "private";

  nodes.internet = lib.mkMerge [
    (webServer "public")
    {
      environment.systemPackages = [
        pkgs.ethtool
        pkgs.nftables
      ];
      networking.interfaces.eth1.ipv4.addresses = [
        {
          address = internet;
          prefixLength = 24;
        }
        {
          address = "1.1.1.1";
          prefixLength = 32;
        }
        {
          address = "8.8.8.8";
          prefixLength = 32;
        }
      ];
      services.dnsmasq = {
        enable = true;
        # `address` covers only the A record. Without `local` the AAAA query goes
        # to an upstream that a sandboxed build doesn't have, and times out.
        resolveLocalQueries = false;
        settings = {
          address = "/example.com/${internet}";
          local = "/example.com/";
          no-resolv = true;
        };
      };
    }
  ];

  testScript =
    { nodes, ... }:
    let
      lan = nodes.lan.networking.primaryIPAddress;
      vm = nodes.vm.networking.primaryIPAddress;
    in
    ''
      start_all()
      lan.wait_for_open_port(80)
      internet.wait_for_open_port(80)
      internet.wait_for_open_port(53)
      vm.wait_for_unit("docker.service")
      vm.wait_for_unit("sshd.service")
      vm.wait_for_unit("prometheus-node-exporter.service")

      vm.succeed("docker load < ${probe}")
      vm.succeed("docker network create app-a", "docker network create app-b")
      flags = "--read-only --cap-drop=ALL --memory 256m --memory-swap 256m --pids-limit 64 -v /etc/apps/resolv.conf:/etc/resolv.conf:ro"
      vm.succeed(f"docker run -d --name app1 --network app-a {flags} -p 127.0.0.1:20001:8080 probe")
      vm.succeed(f"docker run -d --name app2 --network app-a {flags} probe")
      vm.succeed(f"docker run -d --name app3 --network app-b {flags} probe")

      def ip(name):
          return vm.succeed("docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' " + name).strip()

      def gateway(name):
          return vm.succeed("docker inspect -f '{{range .NetworkSettings.Networks}}{{.Gateway}}{{end}}' " + name).strip()

      def in_app(command):
          return f"docker exec app1 timeout 4 {command}"

      def port(host, number):
          return f"nc -z -w 3 {host} {number}"

      def refused(*commands, control=in_app(port("${internet}", 80))):
          """None of them succeeds. Each waits for seconds, so they run beside each
          other, and beside a request like them that must succeed: the VM isn't just
          too busy to answer."""
          started = "".join(f"({c}) >/dev/null 2>&1 & p{i}=$!; " for i, c in enumerate(commands))
          ended = "".join(f"if wait $p{i}; then echo {i}; fi; " for i in range(len(commands)))
          reached = vm.succeed(f"{started}({control}) >/dev/null 2>&1 & control=$!; {ended}wait $control").split()
          assert not reached, [commands[int(i)] for i in reached]

      with subtest("containers run under gVisor without asking for it"):
          # The kernel's own answer. dmesg needs a capability that apps don't have.
          assert "gvisor" in vm.succeed("docker exec app1 cat /proc/version")
          assert "gvisor" not in vm.succeed("cat /proc/version")
          assert vm.succeed("docker inspect -f '{{.HostConfig.Runtime}}' app1").strip() == "runsc"

      with subtest("an app is reachable from the VM, on its published port only"):
          vm.wait_until_succeeds("curl -s -o /dev/null http://127.0.0.1:20001/", timeout=20)
          lan.fail(port("${vm}", 20001))
          vm.succeed("docker exec app2 wget -q -O /dev/null -T 3 http://127.0.0.1:8080/ || docker exec app2 nc -z 127.0.0.1 8080")

      with subtest("an app reaches the web and DNS"):
          assert "public" in vm.succeed(in_app("wget -q -O - http://${internet}/"))
          assert "public" in vm.succeed(in_app("wget -q -O - http://example.com/"))

      # The VM's uplink carries smaller packets than Docker's networks do. Many
      # servers never learn that theirs were too large, so the app's connection
      # must ask for small ones from the start.
      with subtest("an app gets large answers over an uplink with a smaller MTU"):
          internet.succeed(
              "ethtool -K eth1 tso off gso off",
              "nft add table ip small",
              "nft 'add chain ip small out { type filter hook output priority 0; }'",
              "nft add rule ip small out oifname eth1 ip length gt 1400 drop",
          )
          vm.succeed("ip link set eth1 mtu 1400")
          # Control: a client that asks for full-sized packets gets nothing.
          lan.succeed("curl -sf -m 4 http://${nodes.internet.networking.primaryIPAddress}/ | grep public")
          lan.fail("curl -sf -m 4 -o /dev/null http://${nodes.internet.networking.primaryIPAddress}/large")
          vm.succeed(in_app("wget -q -O /dev/null http://${internet}/large"))
          vm.succeed("ip link set eth1 mtu 1500")
          internet.succeed("nft delete table ip small")

      with subtest("an app reaches no other port on the internet"):
          refused(
              in_app(port("${internet}", 8000)),
              in_app(port("${internet}", 22)),
              in_app("nslookup example.com 8.8.8.8"),
          )

      with subtest("an app reaches nothing private"):
          internet.succeed("curl -s http://${lan}/ | grep private")
          refused(in_app(port("${lan}", 80)), in_app(port("${lan}", 8000)))

      with subtest("an app does not reach the VM"):
          lan.succeed(port("${vm}", 22), port("${vm}", 9100))
          for number in [22, 9100, 20001]:
              refused(*[in_app(port(host, number)) for host in [gateway("app1"), "${vm}", "203.0.113.1", gateway("app3")]])

      with subtest("an app does not reach another container"):
          vm.succeed(port(ip("app3"), 8080), port(ip("app2"), 8080))
          refused(in_app(port(ip("app3"), 8080)), in_app(port(ip("app2"), 8080)))

      with subtest("neither does the outside"):
          lan.succeed(f"ip route add {ip('app3')}/32 via ${vm}")
          lan.fail(port(ip("app3"), 8080))

      with subtest("the VM itself opens nothing to private addresses"):
          refused(
              "curl -sf -m 4 http://${lan}/",
              "curl -sf -m 4 http://${internet}:8000/",
              control="curl -sf -m 4 http://${internet}/ | grep public",
          )

      with subtest("the kernel doesn't load drivers that nothing needs"):
          vm.succeed("modprobe fuse")
          vm.fail("modprobe cuse", ": < /dev/cuse")
          vm.fail("grep -w cuse /proc/misc")

      with subtest("the memory limit holds"):
          vm.succeed("grep -q 268435456 $(find /sys/fs/cgroup -path \"*$(docker inspect -f '{{.Id}}' app1)*\" -name memory.max | head -1)")
          vm.fail(f"docker run --rm --network app-a {flags} probe sh -c 'x=a; while :; do x=$x$x; done'")
          # The others don't notice.
          vm.succeed("curl -s -o /dev/null -m 5 http://127.0.0.1:20001/")

      with subtest("appdata enforces a project quota"):
          vm.succeed(
              "mkdir -p /appdata/apps/a/data",
              "xfs_quota -x -c 'project -s -p /appdata/apps/a/data 1001' /appdata",
              "xfs_quota -x -c 'limit -p bhard=50m 1001' /appdata",
          )
          vm.succeed("dd if=/dev/zero of=/appdata/apps/a/data/ok bs=1M count=40")
          vm.fail(f"docker run --rm --network app-a {flags} -v /appdata/apps/a/data:/data probe dd if=/dev/zero of=/data/big bs=1M count=40")
          vm.succeed("dd if=/dev/zero of=/appdata/outside bs=1M count=100")

      # Without it these succeed, so the refusals above are this table's doing.
      with subtest("control: without the guard table, private addresses are open"):
          vm.succeed("nft delete table inet apps-guard")
          vm.succeed(in_app(port("${lan}", 80)), "curl -sf -m 4 http://${lan}/")

      # What comin does when a deploy changes the rules, under running containers.
      with subtest("a firewall reload restores it and keeps apps connected"):
          vm.succeed("systemctl reload nftables")
          vm.fail(in_app(port("${lan}", 80)))
          vm.succeed(in_app("wget -q -O /dev/null http://${internet}/"))
          vm.succeed("curl -s -o /dev/null -m 5 http://127.0.0.1:20001/")

      with subtest("disks survive a reboot, formatted once"):
          vm.succeed("sync")
          vm.shutdown()
          vm.start()
          vm.wait_for_unit("docker.service")
          vm.succeed("test -s /appdata/apps/a/data/ok", "docker image inspect probe")
          vm.succeed("findmnt -no OPTIONS /appdata | grep prjquota")

      with subtest("nothing listens beyond what is meant to"):
          # Loopback aside: SSH, node-exporter and the DHCP client.
          listening = vm.succeed("ss -lntuH | awk '{print $1, $5}'").split("\n")
          public = {
              (line.split()[0], line.rsplit(":", 1)[1])
              for line in listening
              if line and not line.split()[1].startswith(("127.", "[::1]"))
          }
          assert public == {("tcp", "22"), ("tcp", "9100"), ("udp", "68")}, str(public)
          assert "10.0.2.3" not in vm.succeed("resolvectl dns")
    '';
}
