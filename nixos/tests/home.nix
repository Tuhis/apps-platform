# A creator's computer (docs/20-home-apps.md): a machine with ordinary Docker, beside a
# device at home and an "internet" host that also has the platform. The home worker, the
# relay and their connection are the real ones. tests/testdata/home-driver.go stands for
# the publisher.
#
# Every refusal is paired with an ordinary container on the same computer that
# reaches the same, so a test that merely can't connect doesn't pass.
#
# The plugin's templates need a registry. .github/workflows/home.yml builds those.
{ pkgs, lib }:
let
  common = import ./common.nix { inherit pkgs lib; };
  packages = import ../packages.nix { inherit pkgs; };
  inherit (common) internet source;

  builder = packages.homeBuilder;

  certs = pkgs.runCommand "platform-certs" { nativeBuildInputs = [ pkgs.openssl ]; } ''
    mkdir $out && cd $out
    openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 3650 -subj "/CN=ca" -keyout ca.key -out ca.crt
    openssl req -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -subj "/CN=platform" -keyout platform.key -out platform.csr
    printf "subjectAltName=DNS:console.test,DNS:relay.test,DNS:github.test" > ext
    openssl x509 -req -in platform.csr -CA ca.crt -CAkey ca.key -CAcreateserial -days 3650 -extfile ext -out platform.crt
  '';

  # An ordinary container of the computer's owner.
  ordinary = pkgs.dockerTools.buildImage {
    name = "ordinary";
    tag = "latest";
    copyToRoot = [ pkgs.busybox ];
    config.Cmd = [
      "/bin/httpd"
      "-f"
      "-p"
      "8080"
    ];
  };

  # The computer, with the home worker on it.
  home =
    { config, ... }:
    {
      imports = [ computer ];
      environment.systemPackages = [ packages.homeWorker ];
      # The unit as it is installed.
      systemd.packages = [ packages.homeWorker ];
      systemd.services.apps-home = {
        wantedBy = [ "multi-user.target" ];
        path = tools config;
        environment.APPS_HOME_BUILDER = builderName;
        unitConfig.ConditionPathExists = "!/var/hold"; # for the test of a reboot
      };
    };
  # A computer of today has these in its PATH.
  tools = config: [
    pkgs.nftables
    pkgs.coreutils
    config.systemd.package
  ];
  builderName = "${builder.imageName}:${builder.imageTag}";

  computer = {
    virtualisation = {
      docker.enable = true;
      memorySize = 3072;
      cores = 4;
      diskSize = 12288;
    };
    # So that it is our rule which refuses.
    networking.firewall.enable = false;
    networking.dhcpcd.denyInterfaces = [
      "veth*"
      "apph-*"
    ]; # the system's own, and no part of this
    networking.hosts.${internet} = [
      "console.test"
      "relay.test"
      "github.test"
    ];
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
      ];
    };
    security.pki.certificateFiles = [ "${certs}/ca.crt" ];
    boot.kernel.sysctl."vm.panic_on_oom" = lib.mkForce 0;
    environment.systemPackages = [
      pkgs.nftables
      pkgs.curl
    ];
  };

  device = {
    networking.firewall.enable = false;
    services.nginx = {
      enable = true;
      virtualHosts.a = {
        listen =
          map
            (port: {
              addr = "0.0.0.0";
              inherit port;
            })
            [
              80
              631
            ];
        locations."/".return = "200 device";
      };
    };
  };

  # The platform is on the internet, for the computer as for everybody.
  platform = {
    networking.firewall.enable = false;
    networking.interfaces.eth1.ipv4.addresses = [
      {
        address = internet;
        prefixLength = 24;
      }
      {
        address = "1.1.1.1";
        prefixLength = 32;
      }
    ];
    environment.systemPackages = [ pkgs.curl ];
    services.dnsmasq = {
      enable = true;
      resolveLocalQueries = false;
      settings = {
        address = "/example.com/${internet}";
        local = "/example.com/";
        no-resolv = true;
      };
    };
    services.nginx = {
      enable = true;
      virtualHosts =
        let
          tls = port: {
            onlySSL = true;
            sslCertificate = "${certs}/platform.crt";
            sslCertificateKey = "${certs}/platform.key";
            locations."/" = {
              proxyPass = "http://127.0.0.1:${toString port}";
              extraConfig = ''
                proxy_http_version 1.1;
                proxy_set_header Host $host;
                proxy_set_header Upgrade $http_upgrade;
                proxy_set_header Connection $connection_upgrade;
                proxy_read_timeout 1h;
              '';
            };
          };
        in
        {
          web = {
            default = true;
            listen =
              map
                (port: {
                  addr = "0.0.0.0";
                  inherit port;
                })
                [
                  80
                  8000
                ];
            locations."/".return = "200 public";
          };
          "console.test" = tls 9000;
          "relay.test" = tls 9001;
          # As GitHub has releases. tests put them into /srv.
          "github.test" = {
            onlySSL = true;
            sslCertificate = "${certs}/platform.crt";
            sslCertificateKey = "${certs}/platform.key";
            root = "/srv";
          };
        };
      appendHttpConfig = "map $http_upgrade $connection_upgrade { default upgrade; '' close; }";
    };
    systemd.services = {
      relay = {
        wantedBy = [ "multi-user.target" ];
        environment = {
          APPS_DOMAIN = "apps.test";
          RELAY_ADDRESS = "https://relay.test";
          RELAY_KEY_FILE = "${pkgs.writeText "key" "relay-key-of-the-test-0123456789abcdef"}";
          LISTEN = "127.0.0.1:9001";
          ORDERS_LISTEN = "127.0.0.1:9002";
          VISITS_LISTEN = "127.0.0.1:9003";
          METRICS_LISTEN = "127.0.0.1:9004";
        };
        serviceConfig.ExecStart = "${lib.getExe packages.publisher} relay";
      };
      driver = {
        wantedBy = [ "multi-user.target" ];
        environment = {
          RELAY_URL = "http://127.0.0.1:9002";
          RELAY_ADDRESS = "https://relay.test";
          RELAY_KEY_FILE = "${pkgs.writeText "key" "relay-key-of-the-test-0123456789abcdef"}";
          ORDERS_KEY_FILE = "${pkgs.writeText "key" "orders-key-of-the-test-0123456789abcdef"}";
        };
        serviceConfig.ExecStart = "${packages.homeDriver}/bin/drive";
      };
    };
  };

  nodes = {
    inherit home platform;
    lan = device;
  };

  # Starts all, connects the computer, and gives the test script its words.
  prelude =
    nodes:
    preludeOf nodes "home.wait_for_unit('apps-home.service')\nhome.succeed('docker load < ${builder}')";
  preludeOf = nodes: begin: ''
    import contextlib, json, shlex, time, traceback

    lan_ip = "${nodes.lan.networking.primaryIPAddress}"
    home_ip = "${nodes.home.networking.primaryIPAddress}"
    start_all()
    lan.wait_for_open_port(80)
    for number in [80, 443, 53, 9000, 9001, 9002, 9003]:
        platform.wait_for_open_port(number)
    home.wait_for_unit("docker.service")
    home.succeed("docker load < ${ordinary}")
    ${begin}
    home.succeed("docker run -d --name ordinary --restart always -p 9000:8080 ordinary")
    ordinary_since = home.succeed("docker inspect -f '{{.State.StartedAt}}' ordinary")

    failures = []

    @contextlib.contextmanager
    def case(name):
        """One case that fails doesn't hide what the others find."""
        try:
            with subtest(name):
                yield
        except Exception as e:
            traceback.print_exc()
            failures.append(f"{name}: {type(e).__name__} {e}"[:1000])

    def no_failures():
        for f in failures:
            print("FAILED", f)
        assert not failures

    def order(method, path, body="", expect=200):
        data = f"--data-binary {body}" if body else ""
        out = platform.succeed(f"curl -sS -m 100 -X {method} {data} -w '\n%{{http_code}}' {shlex.quote('http://127.0.0.1:9000/orders/v1' + path)}")
        text, status = out.rsplit("\n", 1)
        assert int(status) == expect, f"{method} {path}: {status} {text}"
        return json.loads(text)

    def wait(app, version, timeout=180):
        end = time.monotonic() + timeout
        while time.monotonic() < end:
            d = order("GET", f"/apps/{app}/deployments/{version}")
            if d["state"] in ("live", "failed"):
                print(json.dumps(d, indent=1).replace("\\n", "\n"))
                return d
            time.sleep(0.3)
        raise Exception(f"{app} {version} is still {d['state']}")

    def deploy(app, version, source, state="live"):
        order("PUT", f"/apps/{app}/deployments/{version}", f"@{source}", expect=202)
        d = wait(app, version)
        assert d["state"] == state, d
        return d

    def visits(*apps):
        platform.succeed("curl -sSf -X PUT --data-binary " + shlex.quote(json.dumps({a: True for a in apps})) + " http://127.0.0.1:9000/apps")

    def get(app, path="/", extra=""):
        return platform.succeed(f"curl -sS -m 20 {extra} -H 'Host: {app}.apps.test' http://127.0.0.1:9003{path}")

    def inside(app, script):
        return get(app, "/cgi-bin/run", f"--data-binary {shlex.quote(script)}")

    def status(app):
        return next(a for a in order("GET", "/apps")["apps"] if a["name"] == app)

    def in_ordinary(command):
        return f"docker exec ordinary timeout 5 {command}"

    def port(address):
        host, number = address.rsplit(":", 1)
        return f"nc -z -w 3 {host} {number}"

    def reached(app, *addresses):
        """Those of the addresses that the app reaches. All at once, as each waits for seconds."""
        out = inside(app, "".join(f"({port(a)} && echo {a}) & " for a in addresses) + "wait")
        print(f"{app} reaches: {out}")
        return sorted(out.split())

    def container(app, what):
        return home.succeed(f"docker inspect -f {shlex.quote('{{' + what + '}}')} apps-home-{app}").strip()

    def connect():
        refused = home.fail("apps-home connect https://console.test bad --name attic 2>&1")
        assert "doesn't work" in refused, refused
        out = home.succeed("apps-home connect https://console.test good --name attic 2>&1")
        assert "must show the same number" in out, out
        platform.wait_until_succeeds("curl -sf http://127.0.0.1:9000/orders/v1/apps", timeout=60)
  '';

  sources = {
    web = source { };
    web2 = source { index = "v2"; };
    other = source { index = "another app"; };
    # It changes the data, and doesn't answer.
    broken = source {
      dockerfile = common.runs "";
      start = "echo spoiled > /data/notes; echo it broke; exit 3";
    };
    fails = source {
      dockerfile = ''
        FROM scratch
        COPY bin /bin
        RUN ["/bin/sh", "-c", "echo no such thing; exit 5"]
      '';
    };
    root = source {
      dockerfile = ''
        FROM scratch
        COPY bin /bin
        COPY www /www
        USER root
        CMD ["/bin/httpd", "-f", "-p", "8080", "-h", "/www"]
      '';
    };
    volume = source {
      dockerfile = ''
        FROM scratch
        COPY bin /bin
        VOLUME /var/lib/thing
        CMD ["/bin/httpd", "-f", "-p", "8080"]
      '';
    };
    # A layer of 400 MB that no other build has, and no image.
    large = source {
      dockerfile = ''
        FROM scratch
        COPY bin /bin
        COPY www /www
        RUN ["/bin/sh", "-c", "dd if=/dev/urandom of=/large bs=1M count=400"]
        RUN ["/bin/sh", "-c", "exit 1"]
      '';
      index = "large";
    };
    large2 = source {
      dockerfile = ''
        FROM scratch
        COPY bin /bin
        COPY www /www
        RUN ["/bin/sh", "-c", "dd if=/dev/urandom of=/large bs=1M count=401"]
        RUN ["/bin/sh", "-c", "exit 1"]
      '';
      index = "large2";
    };
    # Who a step is, and time to look at it from outside.
    sleeps = source {
      dockerfile = ''
        FROM scratch
        COPY bin /bin
        COPY www /www
        RUN ["/bin/sleep", "31"]
        CMD ["/bin/httpd", "-f", "-p", "8080", "-h", "/www"]
      '';
      index = "sleeps";
    };
  };
in
{
  home-apps = {
    inherit nodes;
    testScript =
      { nodes, ... }:
      ''
        ${prelude nodes}
        home.succeed("mkdir -p /etc/apps-home", "printf '[limits]\ndisk_gb = 9\napp_data_mb = 20\napp_memory_mb = 128\n' > /etc/apps-home/config.toml")
        print(home.succeed("apps-home reload 2>&1"))

        with subtest("a computer whose builder can't be rootless isn't connected"):
            home.succeed("sysctl -w user.max_user_namespaces=0")
            out = home.fail("apps-home connect https://console.test good --name attic 2>&1")
            assert "the builder can't start" in out, out
            home.succeed("sysctl -w user.max_user_namespaces=10000")
            assert "Connection: none" in home.succeed("apps-home status")

        with subtest("connecting, with a code that works once it is right"):
            connect()
            print(home.succeed("apps-home status"))

        with case("an app is published and visited"):
            d = deploy("notes", 1, "${sources.web}")
            visits("notes", "second", "build")
            assert "v1" in get("notes"), get("notes")
            assert "built" in get("notes", "/built")
            assert status("notes")["state"] == "running"

        with case("it is confined"):
            assert inside("notes", "id -u").strip() == "10001"
            facts = inside("notes", "cat /proc/self/status; touch /x; echo mine > /data/notes; ls /var/run/docker.sock; cat /proc/mounts")
            assert "CapEff:\t0000000000000000" in facts and "CapBnd:\t0000000000000000" in facts, facts
            assert "NoNewPrivs:\t1" in facts and "Seccomp:\t2" in facts, facts
            assert "touch: /x: Read-only" in facts, facts
            group = f"/sys/fs/cgroup/appshome.slice/docker-{container('notes', '.Id')}.scope"
            assert home.succeed(f"cat {group}/memory.max {group}/memory.swap.max {group}/pids.max").split() == ["134217728", "0", "256"]
            together = int(home.succeed("cat /sys/fs/cgroup/appshome.slice/memory.max"))
            total = int(home.succeed("awk '/MemTotal/ {print $2}' /proc/meminfo")) * 1024
            assert abs(together - total // 2) < 1 << 20, (together, total)
            assert home.succeed("cat /sys/fs/cgroup/appshome.slice/cpu.max").split() == ["300000", "100000"]
            assert container("notes", "json .Mounts").count('"Destination"') == 1, container("notes", "json .Mounts")
            assert container("notes", "json .HostConfig.PortBindings") in ("{}", "null")

        # Its name is a word that the home worker uses too.
        with case("an image that wants to be root isn't"):
            deploy("build", 1, "${sources.root}")
            assert inside("build", "id -u").strip() == "10001"

        with case("images that would write elsewhere are refused"):
            d = deploy("volume", 1, "${sources.volume}", state="failed")
            assert "VOLUME" in d["error"], d

        with case("a version that doesn't start gives back the old one and its data"):
            d = deploy("notes", 2, "${sources.broken}", state="failed")
            assert "code 3" in d["error"] and "it broke" in d["output"], d
            assert "v1" in get("notes") and inside("notes", "cat /data/notes").strip() == "mine"
            d = deploy("notes", 3, "${sources.fails}", state="failed")
            assert "no such thing" in d["log"], d

        with case("the next build uses the cache, and so does another app's"):
            d = deploy("notes", 4, "${sources.web2}")
            assert d["log"].count("CACHED") >= 1, d
            d = deploy("second", 1, "${sources.web}")
            assert d["log"].count("CACHED") >= 3, d
            assert "v2" in get("notes") and "v1" in get("second")
            # Only builds get it.
            users = home.succeed("docker ps -aq --filter volume=apps-home-cache").split()
            assert users == [], users

        with case("roll back, stop, start, and what they leave"):
            order("POST", "/apps/notes/rollback/1")
            assert "v1" in get("notes") and inside("notes", "cat /data/notes").strip() == "mine"
            order("POST", "/apps/notes/stop")
            assert "isn't running" in get("notes")
            order("POST", "/apps/notes/start")
            assert "v1" in get("notes")
            # Streams, as a WebSocket would: the visit goes through as it comes.
            assert get("notes", "/cgi-bin/run", "-N --data-binary 'echo one; sleep 1; echo two'").split() == ["one", "two"]

        with case("the data comes as a tar"):
            listing = platform.succeed("curl -sSf http://127.0.0.1:9000/orders/v1/apps/notes/data | tar -tvf -")
            assert "notes" in listing, listing

        with case("orders can't loosen anything"):
            for query in ["memory_mb=4096", "data_mb=9999", "privileged=1"]:
                order("PUT", f"/apps/notes/deployments/9?{query}", "@${sources.web}", expect=400)
            assert status("notes")["limits"]["memory_mb"] == 128

        with case("an app that takes too much memory ends, and comes back"):
            inside("second", "x=a; while :; do x=$x$x; done")
            home.wait_until_succeeds("curl -s -m 2 -o /dev/null http://$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' apps-home-second):8080/", timeout=60)
            assert "v1" in get("notes")
            home.wait_until_succeeds("grep -q '\"kind\": \"memory\"' /var/lib/apps-home/apps/second/app.json", timeout=90)

        with case("an app whose data is too large is stopped"):
            inside("second", "dd if=/dev/zero of=/data/large bs=1M count=40")
            home.wait_until_succeeds("! docker container inspect apps-home-second", timeout=120)
            use = next(a for a in order("GET", "/usage")["apps"] if a["name"] == "second")
            assert use["crashed"] and "memory" in [e["kind"] for e in use["events"]] and use["events"][-1]["kind"] == "data", use
            assert use["data"] >= 20 << 20, use

        with case("a build is nobody on the computer"):
            order("PUT", "/apps/second/deployments/2", "@${sources.sleeps}", expect=202)
            home.wait_until_succeeds("pgrep -f '^/bin/sleep 31'", timeout=60)
            pid = home.succeed("pgrep -f '^/bin/sleep 31'").split()[0]
            facts = home.succeed(f"cat /proc/{pid}/status")
            uid = int([l for l in facts.split("\n") if l.startswith("Uid:")][0].split()[1])
            assert uid >= 1000, facts
            assert "Seccomp:\t2" in facts, facts
            builder = home.succeed("docker inspect -f '{{json .HostConfig}}' apps-home_build")
            b = json.loads(builder)
            assert not b["Privileged"] and sorted(c.removeprefix("CAP_") for c in b["CapAdd"]) == ["SETGID", "SETUID"], builder
            assert not b["Devices"] and not b["Binds"] and b["CgroupParent"] == "appshome.slice", builder
            # Nothing of it is root's, from the outside.
            group = home.succeed("docker inspect -f '{{.Id}}' apps-home_build").strip()
            owners = home.succeed(f"for p in $(cat $(find /sys/fs/cgroup/appshome.slice/docker-{group}.scope -name cgroup.procs)); do stat -c %u /proc/$p; done").split()
            assert owners and "0" not in owners, owners
            # The home worker ends, and with it the build. The app stays as it was.
            home.succeed("systemctl restart apps-home")
            platform.wait_until_succeeds("curl -sf http://127.0.0.1:9000/orders/v1/apps", timeout=60)
            home.wait_until_succeeds("! docker container inspect apps-home_build", timeout=30)
            home.fail("pgrep -f '^/bin/sleep 31'")
            d = wait("second", 2)
            assert d["state"] == "failed" and "interrupted" in d["error"], d
            assert "v1" in get("notes")
            deploy("second", 3, "${sources.other}")
            assert "another app" in get("second")

        def cache_size():
            return int(home.succeed("du -sm $(docker volume inspect -f '{{.Mountpoint}}' apps-home-cache) | cut -f1"))

        with case("the cache stays below its limit, and can be emptied"):
            # A tenth of a disk of 12 GB is less than 10 GB.
            limit = int(home.succeed("df -BM --output=size / | tail -1").strip().rstrip("M")) // 10
            for i, s in enumerate(["${sources.large}", "${sources.large2}", "${sources.large}"]):
                deploy("large", i + 1, s, state="failed")
            size = cache_size()
            assert 300 < size < limit + 200, (size, limit)
            home.succeed("apps-home cache clear")
            home.fail("docker volume inspect apps-home-cache")
            d = deploy("notes", 10, "${sources.web2}")
            assert "CACHED" not in d["log"], d

        with case("a broken cache is emptied, and the build works"):
            home.succeed("find $(docker volume inspect -f '{{.Mountpoint}}' apps-home-cache) -name '*.db' -exec sh -c 'head -c 100000 /dev/urandom > \"$1\"' _ {} ';'")
            d = deploy("notes", 11, "${sources.web2}")
            assert "without the cache" in d["log"] and "v2" in get("notes"), d

        with case("an app is deleted, and its data kept"):
            order("DELETE", "/apps/notes")
            home.fail("docker container inspect apps-home-notes", "docker network inspect apps-home-notes")
            assert home.succeed("cat /var/lib/apps-home/trash/notes-*/data/notes").strip() == "mine"
            assert "notes" not in [a["name"] for a in order("GET", "/apps")["apps"]]

        with case("disconnecting leaves the computer as it was"):
            home.succeed("apps-home disconnect")
            assert home.succeed("docker ps -a --format '{{.Names}}'").split() == ["ordinary"]
            assert home.succeed("docker images -q --filter label=apps.home.image") == ""
            assert home.succeed("docker inspect -f '{{.State.StartedAt}}' ordinary") == ordinary_since
            platform.fail("curl -sf -m 10 http://127.0.0.1:9000/orders/v1/apps")

        no_failures()
      '';
  };

  home-network = {
    inherit nodes;
    testScript =
      { nodes, ... }:
      let
        # A step prints what it reaches, and that it reaches anything at all.
        tries =
          addresses: index:
          source {
            dockerfile = ''
              FROM scratch
              COPY bin /bin
              COPY www /www
              RUN ["/bin/start"]
              CMD ["/bin/httpd", "-f", "-p", "8080", "-h", "/www"]
            '';
            inherit index;
            # /www/more has those that only the running test knows.
            start = ''
              for a in ${lib.concatStringsSep " " addresses} $(cat /www/more); do
                echo "TRIED=$a"
                (nc -z -w 3 ''${a%:*} ''${a#*:} && echo "REACHED=$a") &
              done
              wait
              nc -z -w 3 example.com 80 && echo CONTROL=ok
              true
            '';
          };
        home = nodes.home.networking.primaryIPAddress;
        lan = nodes.lan.networking.primaryIPAddress;
        bad = [
          "${lan}:80"
          "${lan}:631"
          "${home}:9000"
          "203.0.113.1:9000"
          "172.17.0.1:9000"
          "10.0.2.15:9000"
        ];
        probe = tries (
          bad
          ++ [
            "172.17.0.2:8080"
            "${internet}:8000"
          ]
        );
      in
      ''
        ${prelude nodes}
        with subtest("connecting"):
            connect()

        deploy("one", 1, "${sources.web}")
        deploy("two", 1, "${sources.other}")
        visits("one", "two")
        ordinary_ip = home.succeed("docker inspect -f '{{.NetworkSettings.Networks.bridge.IPAddress}}' ordinary").strip()
        assert ordinary_ip == "172.17.0.2", ordinary_ip
        two_ip = container("two", "(index .NetworkSettings.Networks \"apps-home-two\").IPAddress")
        gateway = container("one", "(index .NetworkSettings.Networks \"apps-home-one\").Gateway")

        private = ${builtins.toJSON bad}
        closed = private + [f"{ordinary_ip}:8080", f"{two_ip}:8080", f"{gateway}:9000", "${internet}:8000"]

        def ordinary_reaches(*addresses):
            for a in addresses:
                home.succeed(in_ordinary(port(a)))

        def step_reaches_nothing(version, probe):
            """Nothing but the internet, from a build step: also not the other app."""
            address = container("two", "(index .NetworkSettings.Networks \"apps-home-two\").IPAddress") + ":8080"
            home.succeed(port(address))
            platform.succeed("rm -rf /tmp/probe; mkdir /tmp/probe", f"tar -xzf {probe} -C /tmp/probe", "chmod -R u+w /tmp/probe", f"echo {address} > /tmp/probe/www/more", "tar -czf /tmp/probe.tar.gz -C /tmp/probe .")
            log = deploy("three", version, "/tmp/probe.tar.gz")["log"]
            assert f"TRIED={address}" in log and "CONTROL=ok" in log and "REACHED=" not in log, log

        with case("an app reaches the internet, and nothing at home"):
            # Neither would an ordinary container reach another network's: Docker stops that.
            ordinary_reaches(*private, "${internet}:8000", "${internet}:80")
            home.succeed(port(f"{two_ip}:8080"))
            assert reached("one", *closed, "${internet}:80") == ["${internet}:80"]
            assert reached("one", "example.com:80", "1.1.1.1:53") == ["1.1.1.1:53", "example.com:80"]
            # Nobody at home reaches an app either, but through the platform.
            lan.succeed(f"ip route add {two_ip}/32 via {home_ip}")
            lan.succeed(port(f"{home_ip}:9000"))
            lan.fail(port(f"{two_ip}:8080"))
            home.fail(in_ordinary(port(f"{two_ip}:8080")))
            # Nor does another user of the computer.
            home.fail(f"runuser -u nobody -- {port(f'{two_ip}:8080')}")

        with case("neither does a build step"):
            step_reaches_nothing(1, "${probe "a"}")

        with case("an exception is for one app, one device and one port"):
            order("GET", "/apps")
            home.succeed("mkdir -p /etc/apps-home", f"printf '[[firewall.allow]]\napp = \"one\"\nto = \"{lan_ip}:631\"\n[[firewall.allow]]\napp = \"one\"\nto = \"{home_ip}:9000\"\n' > /etc/apps-home/config.toml", "apps-home reload")
            assert reached("one", *closed) == sorted([f"{lan_ip}:631", f"{home_ip}:9000"]), reached("one", *closed)
            assert reached("two", *private) == []
            step_reaches_nothing(2, "${probe "b"}")
            assert status("one")["exceptions"] == 2 and status("two")["exceptions"] == 0
            assert order("GET", "/apps")["firewall"]

        with case("a mistake in the file changes nothing"):
            before = home.succeed("nft list table inet apps_home")
            home.succeed("cp /etc/apps-home/config.toml /tmp/good", "printf '[firewall]\nenabled = flase\n' > /etc/apps-home/config.toml")
            out = home.fail("apps-home reload 2>&1")
            assert "line 2" in out, out
            assert home.succeed("nft list table inet apps_home") == before
            assert reached("one", f"{lan_ip}:631", f"{lan_ip}:80") == [f"{lan_ip}:631"]

        with case("taking it back ends what is open"):
            home.succeed("rm /etc/apps-home/config.toml", "apps-home reload")
            home.wait_until_succeeds("curl -s -m 2 -o /dev/null http://$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' apps-home-one):8080/", timeout=30)
            assert reached("one", *closed) == []

        with case("turned off, it is off for apps and not for builds"):
            home.succeed("printf '[firewall]\nenabled = false\n' > /etc/apps-home/config.toml", "apps-home reload")
            assert reached("one", *private) == sorted(private), reached("one", *private)
            assert reached("one", f"{two_ip}:8080") == []
            step_reaches_nothing(3, "${probe "c"}")
            assert not order("GET", "/apps")["firewall"]
            home.succeed("rm /etc/apps-home/config.toml", "apps-home reload")
            home.wait_until_succeeds("curl -s -m 2 -o /dev/null http://$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' apps-home-one):8080/", timeout=30)
            assert reached("one", *private) == []

        with case("a rule that somebody removed comes back"):
            before = container("one", ".Id")
            home.succeed("nft flush ruleset")
            home.wait_until_succeeds("nft list table inet apps_home", timeout=20)
            # What the app opened meanwhile has ended with it.
            home.wait_until_succeeds(f"test $(docker inspect -f '{{{{.Id}}}}' apps-home-one) != {before}", timeout=30)
            home.succeed("systemctl restart docker") # which had its rules there too
            home.wait_until_succeeds("docker exec ordinary true", timeout=60)
            home.wait_until_succeeds("curl -s -m 2 -o /dev/null http://$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' apps-home-one):8080/", timeout=60)
            ordinary_reaches(*private)
            assert reached("one", *private, "${internet}:80") == ["${internet}:80"]

        with case("without the rule, no app runs"):
            # Another program owns a table of that name, which then nobody else can change.
            home.succeed("systemd-run --unit=owner sh -c '(echo \"delete table inet apps_home\"; echo \"add table inet apps_home { flags owner; }\"; ${pkgs.coreutils}/bin/sleep 1000) | ${pkgs.nftables}/bin/nft -i'")
            home.wait_until_succeeds("test -z \"$(docker ps -q --filter label=apps.home)\"", timeout=30)
            home.succeed(in_ordinary("true"))
            assert "no app runs" in home.succeed("apps-home status")
            assert order("GET", "/apps").get("problem")
            d = deploy("two", 2, "${sources.web}", state="failed")
            assert "firewall" in d["error"], d
            home.succeed("systemctl stop owner")
            home.wait_until_succeeds("test $(docker ps -q --filter label=apps.home | wc -l) = 3", timeout=90)

        with case("after a restart of the computer, apps wait for the rule"):
            home.succeed("touch /var/hold", "sync")
            home.shutdown()
            home.start()
            home.wait_for_unit("docker.service")
            home.wait_until_succeeds("docker exec ordinary true", timeout=60)
            home.fail("nft list table inet apps_home")
            time.sleep(3)
            assert home.succeed("docker ps -q --filter label=apps.home") == ""
            home.succeed("rm /var/hold", "systemctl start apps-home")
            home.wait_until_succeeds("test $(docker ps -q --filter label=apps.home | wc -l) = 3", timeout=60)
            platform.wait_until_succeeds("curl -sf http://127.0.0.1:9000/orders/v1/apps", timeout=60)
            home.wait_until_succeeds("curl -s -m 2 -o /dev/null http://$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' apps-home-one):8080/", timeout=30)
            ordinary_reaches(*private)
            assert reached("one", *private, "${internet}:80") == ["${internet}:80"]
            assert status("one")["current"] == 1

        # Without it these succeed, so the refusals above are this rule's doing.
        with case("control: without the home worker and its rule, an app's network is open"):
            home.succeed("systemctl stop apps-home", "nft delete table inet apps_home")
            home.succeed(f"docker run --rm --network apps-home-one ordinary {port(f'{lan_ip}:80')}")

        no_failures()
      '';
  };

  # Releases, as cmd/home-worker/release.sh makes them, but for what GitHub signs:
  # the program that checks it is a script here, and its real one has tests of its own.
  home-updates =
    let
      # One with another version in it takes no second build.
      place = "7.7.7";
      program =
        change:
        packages.homeWorker.overrideAttrs (_: {
          ldflags = [
            "-s"
            "-w"
            "-X main.version=${place}"
          ];
          postPatch = change;
        });
      good = program "";
      deaf = program "substituteInPlace internal/home/link.go --replace-fail /v1/connect/ /v1/nothing/";
      idle = program "sed -i '1i exit 97' internal/homeworker/build.sh";
      verify = pkgs.writeScript "verify" ''
        #!/bin/sh
        [ "$(cat "$2")" = "signed $(sha256sum < "$1")" ] || { echo "nobody signed this"; exit 1; }
      '';
      # Go's image, which says which one it is.
      image =
        word:
        pkgs.runCommand "go.tar" { nativeBuildInputs = [ pkgs.skopeo ]; } ''
          skopeo --tmpdir . copy --insecure-policy docker-archive:${
            pkgs.dockerTools.buildImage {
              name = "golang";
              tag = "1.27-alpine";
              copyToRoot = [
                pkgs.pkgsStatic.busybox
                (pkgs.writeTextDir "www/which" word)
              ];
            }
          } oci:layout
          printf golang:1.27-alpine > layout/name
          tar -cf $out -C layout name index.json oci-layout blobs
        '';
      release =
        {
          version,
          from ? good,
          word ? "one",
        }:
        assert lib.stringLength version == lib.stringLength place;
        ''
          mkdir -p $out/v${version} tmp && cd tmp
          sed 's/${lib.escapeRegex place}/${version}/g' ${from}/bin/apps-home > apps-home
          cp ${verify} apps-home-verify
          cp ${../../cmd/home-worker}/*.service ${../../cmd/home-worker}/*.timer .
          chmod -R u+w . && chmod 755 apps-home apps-home-verify
          tar -czf $out/v${version}/apps-home-amd64.tar.gz *
          cp ${image word} $out/v${version}/go-amd64.tar
          cd $out/v${version}
          for f in apps-home-amd64.tar.gz go-amd64.tar; do
            printf '{"%s":{"sha256":"%s","size":%s}}\n' $f $(sha256sum $f | cut -d' ' -f1) $(stat -c %s $f)
          done | jq -s '{version: "${version}", files: add}' > release.json
          printf 'signed %s' "$(sha256sum < release.json)" > release.sigstore.json
          cd $NIX_BUILD_TOP && rm -rf tmp
        '';
      releases = pkgs.runCommand "releases" { nativeBuildInputs = [ pkgs.jq ]; } (
        lib.concatMapStrings release [
          { version = "1.0.0"; }
          {
            version = "1.1.0";
            word = "two";
          }
          {
            version = "1.2.0";
            from = deaf;
            word = "three";
          }
          {
            version = "1.3.0";
            from = idle;
            word = "four";
          }
          { version = "1.4.0"; }
        ]
      );
      settings = {
        # NixOS has no place for units that programs install.
        APPS_HOME_UNITS = "/run/systemd/system";
        APPS_HOME_TAGS = "https://github.test/tags";
        APPS_HOME_FILES = "https://github.test/v";
        APPS_HOME_WITHIN = "25s";
        APPS_HOME_BUILDER = builderName;
      };
      begins = source {
        dockerfile = ''
          FROM golang:1.27-alpine
          COPY bin/start /bin/start
          CMD ["/bin/httpd", "-f", "-p", "8080", "-h", "/www"]
        '';
      };
    in
    {
      nodes = nodes // {
        home =
          { config, ... }:
          {
            imports = [ computer ];
            # It is installed where root's shell finds it elsewhere.
            environment.systemPackages = [
              pkgs.getconf
              (pkgs.writeShellScriptBin "apps-home" ''exec /usr/local/bin/apps-home "$@"'')
            ];
            environment.variables = settings;
            environment.etc."drop-in".text = ''
              [Service]
              Environment=PATH=${lib.makeBinPath (tools config)} ${
                lib.concatStringsSep " " (lib.mapAttrsToList (n: v: "${n}=${v}") settings)
              }
              ReadWritePaths=-/run/systemd/system
            '';
          };
      };
      testScript =
        { nodes, ... }:
        ''
          ${preludeOf nodes ""}

          def offer(*versions):
              platform.succeed("mkdir -p /srv", "cp -rn --no-preserve=mode ${releases}/* /srv/")
              tags = json.dumps([{"ref": f"refs/tags/home-worker/v{v}"} for v in versions], indent=2)
              platform.succeed(f"echo {shlex.quote(tags)} > /srv/tags")

          def there():
              "All that installing could leave."
              return home.succeed(
                  "(find /usr/local /run/systemd/system /etc/apps-home /var/lib/apps-home 2>/dev/null || true) | sort",
                  "docker ps -a --format '{{.ID}} {{.Names}}'; docker network ls -q; docker volume ls -q; docker images -aq",
                  "nft list tables; systemctl list-units --all --no-legend --plain 'apps*' | cat; ls /run/systemd/system.control 2>/dev/null || true",
              )

          def runs(version):
              "Also that nothing else is left of another."
              assert f"Version: {version}\n" in home.succeed("apps-home status")
              assert home.succeed("ls /usr/local/lib/apps-home").split() == [version, "current", "proven"], home.succeed("ls /usr/local/lib/apps-home")
              home.succeed("nft list table inet apps_home")
              platform.wait_until_succeeds("curl -sf http://127.0.0.1:9000/orders/v1/apps", timeout=30)
              assert order("GET", "/apps")["version"] == version

          def update(expect=True):
              "As the timer does it."
              home.execute("systemctl start apps-home-update")
              log = home.succeed("journalctl -u apps-home-update -o cat -I")
              print(log)
              failed = home.execute("systemctl is-failed -q apps-home-update")[0] == 0
              assert failed != expect, log
              return log

          builds = 0
          def begins_with(word):
              "What builds of the Go template begin with."
              global builds
              builds += 1
              deploy("build", builds, "${begins}")
              assert get("build", "/which") == word, get("build", "/which")

          with subtest("installing"):
              # The directories that an ordinary computer has. The timer's own first run would
              # come in the middle of a case.
              home.succeed("mkdir -p /usr/local/bin /usr/local/lib /run/systemd/system/{multi-user,timers}.target.wants",
                  "mkdir -p /run/systemd/system/{apps-home.service,apps-home-update.service,apps-home-update.timer}.d",
                  "printf '[Timer]\nOnBootSec=\nOnBootSec=1d\n' > /run/systemd/system/apps-home-update.timer.d/test.conf",
                  "cp /etc/drop-in /run/systemd/system/apps-home.service.d/test.conf", "cp /etc/drop-in /run/systemd/system/apps-home-update.service.d/test.conf")
              before = there()
              offer("1.0.0")
              print(home.succeed("sh ${../../cmd/home-worker/install.sh} 2>&1"))
              home.succeed("systemctl is-active apps-home apps-home-update.timer")
              home.succeed("docker load < ${builder}")
              connect()
              runs("1.0.0")
              deploy("notes", 1, "${sources.web}")
              visits("notes", "build")
              begins_with("one")
              app = container("notes", ".Id") + container("notes", ".State.StartedAt")
              # Somebody who uses it all the time, without the connection in between.
              address = container("notes", "range .NetworkSettings.Networks}}{{.IPAddress}}{{end")
              home.succeed("systemd-run --unit=visitor sh -c 'while ${pkgs.coreutils}/bin/sleep 0.1; do ${pkgs.curl}/bin/curl -sf -m 2 -o /dev/null http://" + address + ":8080/ || echo one >> /tmp/missed; done'")

          def apps_went_on():
              assert container("notes", ".Id") + container("notes", ".State.StartedAt") == app
              home.succeed("systemctl is-active visitor")
              assert home.succeed("cat /tmp/missed 2>/dev/null || true") == ""
              assert "v1" in get("notes")

          with case("nothing new changes nothing"):
              since = home.succeed("systemctl show -p ActiveEnterTimestampMonotonic apps-home")
              assert "is the newest" in update()
              assert home.succeed("systemctl show -p ActiveEnterTimestampMonotonic apps-home") == since

          with case("an update, with updates off and on"):
              offer("1.0.0", "1.1.0")
              home.succeed("printf '[updates]\nenabled = false\n' > /etc/apps-home/config.toml", "apps-home reload")
              update()
              runs("1.0.0")
              assert order("GET", "/apps")["update"] == {"waiting": "1.1.0"}
              home.succeed("echo > /etc/apps-home/config.toml", "apps-home reload")
              update()
              runs("1.1.0")
              assert "update" not in order("GET", "/apps")
              begins_with("two")
              apps_went_on()

          with case("one that doesn't connect is taken back"):
              offer("1.1.0", "1.2.0")
              assert "doesn't connect" in update(expect=False)
              runs("1.1.0")
              assert "1.2.0 was taken back" in order("GET", "/apps")["update"]["problem"]
              begins_with("two")
              apps_went_on()
              assert "less than a day ago" in update()

          with case("one that can't build is taken back"):
              offer("1.1.0", "1.3.0")
              assert "can't start" in update(expect=False)
              runs("1.1.0")
              begins_with("two")
              apps_went_on()

          with case("one that was cut off on trial is judged later"):
              home.succeed("rm /var/lib/apps-home/update.json")
              offer("1.1.0", "1.2.0")
              home.succeed("systemctl start --no-block apps-home-update")
              home.wait_until_succeeds("test $(readlink /usr/local/lib/apps-home/current) = 1.2.0", timeout=120)
              home.succeed("systemctl kill -s KILL apps-home-update")
              home.wait_until_succeeds("systemctl is-failed apps-home-update")
              offer("1.1.0")
              assert "was on trial" in update(expect=False)
              runs("1.1.0")
              apps_went_on()

          with case("one that isn't rightly signed isn't installed, and then is"):
              offer("1.1.0", "1.4.0")
              platform.succeed("mv /srv/v1.4.0/release.sigstore.json /srv/kept")
              assert "404" in update(expect=False)
              platform.succeed("cp /srv/v1.1.0/release.sigstore.json /srv/v1.4.0/")
              assert "nobody signed this" in update(expect=False)
              platform.succeed("mv /srv/kept /srv/v1.4.0/release.sigstore.json", "cp /srv/v1.1.0/go-amd64.tar /srv/v1.4.0/")
              assert "isn't the file that was signed" in update(expect=False)
              runs("1.1.0")
              platform.succeed("rm -r /srv/v1.4.0")
              offer("1.1.0", "1.4.0")
              update()
              runs("1.4.0")
              begins_with("one")
              apps_went_on()

          with case("removing leaves the computer as it was"):
              home.succeed("systemctl stop visitor")
              out = home.fail("apps-home uninstall 2>&1")
              assert "disconnect" in out, out
              home.succeed("apps-home disconnect")
              out = home.succeed("apps-home uninstall 2>&1")
              assert "data of apps is still" in out, out
              # A case above changed it, and what a person changed stays.
              assert "config.toml is still there" in out, out
              home.succeed("rm -r /etc/apps-home")
              home.succeed("test -d /var/lib/apps-home/trash/notes-*", "rm -r /var/lib/apps-home")
              after = there()
              assert after == before, f"{before}\n---\n{after}"
              assert home.succeed("docker inspect -f '{{.State.StartedAt}}' ordinary") == ordinary_since

          no_failures()
        '';
    };
}
