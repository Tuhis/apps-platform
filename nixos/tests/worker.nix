# Boots the VM's real modules and publishes apps the way the publisher will: over
# mTLS from another machine. The apps are good, broken and hostile ones.
{ pkgs, lib, ... }:
let
  # Throwaway certificates, made when the test is built.
  certs =
    pkgs.runCommand "test-certs"
      {
        nativeBuildInputs = [ pkgs.openssl ];
      }
      ''
        mkdir $out && cd $out
        ca() {
          openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 3650 \
            -subj "/CN=$1" -keyout $1.key -out $1.crt
        }
        cert() { # name, CA, usage
          openssl req -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -subj "/CN=$1" -keyout $1.key -out $1.csr
          printf "subjectAltName=DNS:$1\nextendedKeyUsage=$3" > ext
          openssl x509 -req -in $1.csr -CA $2.crt -CAkey $2.key -CAcreateserial -days 3650 -extfile ext -out $1.crt
        }
        ca ca
        cert apps-worker ca serverAuth
        cert apps-publisher ca clientAuth
        cert someone-else ca clientAuth
      '';

  # The client's other address, outside every range that the firewall treats as
  # private.
  internet = "203.0.113.10";

  # An app needs no registry: FROM scratch, with a static busybox in the upload.
  busybox = pkgs.pkgsStatic.busybox;
  source =
    {
      dockerfile ? ''
        FROM scratch
        COPY bin /bin
        COPY www /www
        RUN ["/bin/sh", "-c", "echo built > /www/built"]
        CMD ["/bin/httpd", "-f", "-p", "8080", "-h", "/www"]
      '',
      index ? "v1",
      start ? "",
    }:
    pkgs.runCommand "source.tar.gz" { } ''
      mkdir -p bin www/cgi-bin
      cp ${busybox}/bin/busybox bin/
      for tool in sh httpd cat echo dd sleep nc env ls ln rm id kill head timeout touch; do ln -s busybox bin/$tool; done
      cp ${pkgs.writeText "Dockerfile" dockerfile} Dockerfile
      cp ${pkgs.writeText "index.html" index} www/index.html
      cp ${pkgs.writeScript "start" "#!/bin/sh\n${start}"} bin/start
      # Runs what it is sent, as an app that was taken over would.
      cp ${pkgs.writeScript "run" "#!/bin/sh\necho 'Content-Type: text/plain'\necho\nexec 2>&1\n. /dev/stdin\n"} www/cgi-bin/run
      cp ${pkgs.writeScript "headers" "#!/bin/sh\nprintf 'Content-Type: text/plain\r\nX-Long: %0'\"$QUERY_STRING\"'d\r\n\r\nok' 0\n"} www/cgi-bin/headers
      tar czf $out --owner=0 --group=0 .
    '';
  runs = start: ''
    FROM scratch
    COPY bin /bin
    COPY www /www
    CMD ["/bin/start"]
  '';
  steps = script: ''
    FROM scratch
    COPY bin /bin
    RUN ["/bin/sh", "-c", "${script}"]
    CMD ["/bin/httpd", "-f", "-p", "8080"]
  '';

  sources = {
    v1 = source { };
    v2 = source { index = "v2"; };
    broken = source { dockerfile = steps "echo this step fails; exit 3"; };
    nodockerfile = pkgs.runCommand "source.tar.gz" { } "mkdir a; touch a/README; tar czf $out -C a .";
    volume = source {
      dockerfile = "FROM scratch\nCOPY bin /bin\nVOLUME /cache\nCMD [\"/bin/httpd\", \"-f\", \"-p\", \"8080\"]\n";
    };
    crash = source {
      dockerfile = runs "";
      start = "echo wrecked > /data/note; echo cannot find my config; exit 7";
    };
    silent = source {
      dockerfile = runs "";
      start = "echo wrecked > /data/note; echo listening on the wrong port; exec httpd -f -p 9999";
    };
    reach = source {
      dockerfile = steps "nc -z -w 3 ${internet} 80 && echo WEB; nc -z -w 3 CLIENT 80 && echo REACHED; echo tried; exit 1";
    };
    fill = source {
      dockerfile = steps "dd if=/dev/zero of=/big bs=1M count=600 && echo FILLED; exit 1";
    };
    slow = source { dockerfile = steps "sleep 600"; };
  };

  # Makes a running process make a system call that gVisor's filter forbids, as
  # an exploit in it might.
  forbidden = pkgs.runCommandCC "forbidden" { } ''
    mkdir -p $out/bin
    cat > forbidden.c <<'C'
    #include <errno.h>
    #include <stdio.h>
    #include <stdlib.h>
    #include <sys/ptrace.h>
    #include <sys/syscall.h>
    #include <sys/user.h>
    #include <sys/wait.h>
    int main(int argc, char **argv) {
      pid_t p = atoi(argv[1]);
      struct user_regs_struct r;
      if (ptrace(PTRACE_ATTACH, p, 0, 0) || waitpid(p, 0, __WALL) < 0 || ptrace(PTRACE_GETREGS, p, 0, &r)) return perror("attach"), 1;
      /* It waits in a system call, so the instruction for one is right behind it. */
      errno = 0;
      if ((ptrace(PTRACE_PEEKTEXT, p, r.rip - 2, 0) & 0xffff) != 0x050f || errno) return fprintf(stderr, "not in a system call\n"), 1;
      r.rip -= 2; r.rax = SYS_acct; r.orig_rax = -1;
      if (ptrace(PTRACE_SETREGS, p, 0, &r) || ptrace(PTRACE_DETACH, p, 0, 0)) return perror("change"), 1;
      return 0;
    }
    C
    $CC -Wall forbidden.c -o $out/bin/forbidden
  '';
  # Stands for a gVisor that somebody has taken over: a program of that name that
  # starts another.
  hijacked = pkgs.runCommandCC "hijacked" { } ''
    mkdir -p $out/bin
    cat > hijacked.c <<'C'
    #include <sys/wait.h>
    #include <unistd.h>
    int main(int argc, char **argv) {
      if (!fork()) { execv(argv[1], argv + 1); _exit(1); }
      return wait(0) < 0;
    }
    C
    $CC -Wall hijacked.c -o $out/bin/runsc
  '';

  # Listens for alarms like the publisher: it comes back after a break, and asks
  # for what came after the last line.
  listen = pkgs.writeShellScript "listen" ''
    PATH=${pkgs.coreutils}/bin
    touch /tmp/alarms
    while :; do
      after=$(tail -n 1 /tmp/alarms | ${lib.getExe pkgs.jq} -r '.cursor // ""')
      ${lib.getExe pkgs.curl} -sN -G ''${after:+--data-urlencode "after=$after"} "$@" >> /tmp/alarms
      sleep 1
    done
  '';
in
{
  name = "worker";

  nodes.vm = {
    imports = [
      ../modules/base.nix
      ../modules/disks.nix
      ../modules/firewall.nix
      ../modules/containers.nix
      ../modules/metrics.nix
      ../modules/worker.nix
      ../modules/audit.nix
    ];
    apps.worker.settings = {
      CertFile = "${certs}/apps-worker.crt";
      KeyFile = "${certs}/apps-worker.key";
      CAFile = "${certs}/ca.crt";
      StartTimeout = "20s";
      BuildTimeout = "60s";
      BuildDisk = 512 * 1024 * 1024;
      BuildMemory = 1024 * 1024 * 1024;
    };
    networking.interfaces.eth1.ipv4.addresses = [
      {
        address = "203.0.113.1";
        prefixLength = 24;
      }
    ];
    # A gVisor of another build, for the test to switch to like comin does.
    system.switch.enable = lib.mkForce true;
    specialisation.other.configuration.virtualisation.docker.daemon.settings.runtimes.runsc.path =
      lib.mkForce "${
        pkgs.runCommand "other-gvisor" { } ''
          cp -r --no-preserve=mode ${pkgs.gvisor} $out
          chmod -R +x $out/bin
          sed -i "s|${pkgs.gvisor}|$out|g" $out/bin/runsc
        ''
      }/bin/runsc";
    # See isolation.nix for these three.
    boot.kernel.sysctl."vm.panic_on_oom" = lib.mkForce 0;
    systemd.services."serial-getty@ttyS0".enable = lib.mkForce false;
    virtualisation = {
      memorySize = 4096;
      cores = 4;
      emptyDiskImages = [
        {
          size = 16384;
          driveConfig.deviceExtraOpts.serial = "data";
        }
        {
          size = 4096;
          driveConfig.deviceExtraOpts.serial = "appdata";
        }
      ];
      fileSystems = {
        inherit ((import ../modules/disks.nix { inherit pkgs; }).fileSystems) "/data" "/appdata";
      };
    };
  };

  # Stands for the publisher, for the edge, for a private host and, on another
  # address, for the internet.
  nodes.client = {
    networking.firewall.enable = false;
    networking.interfaces.eth1.ipv4.addresses = [
      {
        address = internet;
        prefixLength = 24;
      }
    ];
    services.nginx = {
      enable = true;
      # Without a virtual host, nginx listens on nothing.
      virtualHosts.default.default = true;
    };
    environment.systemPackages = [ pkgs.curl ];
  };

  testScript =
    { nodes, ... }:
    let
      vm = nodes.vm.networking.primaryIPAddress;
      client = nodes.client.networking.primaryIPAddress;
      # The address is only known here.
      reach = pkgs.runCommand "source.tar.gz" { } ''
        mkdir a && tar xzf ${sources.reach} -C a
        sed -i 's/CLIENT/${client}/' a/Dockerfile
        tar czf $out --owner=0 --group=0 -C a .
      '';
    in
    ''
      import json, re, shlex, time

      start_all()
      client.wait_for_open_port(80, timeout=120)
      vm.wait_for_unit("apps-worker.service", timeout=180)
      vm.wait_for_unit("apps-caddy.service", timeout=180)
      client.wait_until_succeeds("nc -z ${vm} 8444", timeout=60)

      def curl(cert="apps-publisher"):
          identity = f"--cert ${certs}/{cert}.crt --key ${certs}/{cert}.key" if cert else ""
          return f"curl -sS -m 90 --cacert ${certs}/ca.crt {identity} --connect-to apps-worker:8444:${vm}:8444 https://apps-worker:8444/v1"

      def api(method, path, body="", expect=200):
          data = f"--data-binary {body}" if body else ""
          out = client.succeed(f"{curl()}{shlex.quote(path)} -X {method} {data} -w '\n%{{http_code}}'")
          text, status = out.rsplit("\n", 1)
          assert int(status) == expect, f"{method} {path}: {status} {text}"
          return json.loads(text)

      def wait(app, version, timeout=120):
          for _ in range(timeout):
              d = api("GET", f"/apps/{app}/deployments/{version}")
              if d["state"] in ("live", "failed"):
                  print(json.dumps(d, indent=1))
                  return d
              time.sleep(1)
          raise Exception(f"{app} {version} is still {d['state']}")

      def deploy(app, version, source, query="", state="live"):
          api("PUT", f"/apps/{app}/deployments/{version}{query}", f"@{source}", expect=202)
          d = wait(app, version)
          assert d["state"] == state, d
          return d

      def get(app, path="/", extra=""):
          return client.succeed(f"curl -sS -m 10 {extra} -H 'Host: {app}.apps.tuhis.fi' http://${vm}:8080{path}")

      def inside(app, script):
          return get(app, "/cgi-bin/run", f"--data-binary {shlex.quote(script)}")

      def serves(app, text):
          assert text in get(app), f"{app} doesn't serve {text}"

      with subtest("only the publisher's certificate gets in"):
          assert api("GET", "/apps") == {"apps": []}
          client.fail(f"{curl(None)}/apps")
          client.fail(f"{curl('someone-else')}/apps")

      # From here on, everything that isn't an attack must pass without an alarm.
      client.succeed("systemd-run --unit=listen ${listen} --cacert ${certs}/ca.crt --cert ${certs}/apps-publisher.crt --key ${certs}/apps-publisher.key --connect-to apps-worker:8444:${vm}:8444 https://apps-worker:8444/v1/alarms")

      def heard():
          return [json.loads(l) for l in client.succeed("cat /tmp/alarms").splitlines() if l.endswith("}")]

      def alarms():
          return [l for l in heard() if "kind" in l]

      def alarm(kind, program, count=1):
          """Waits for the alarms, and forgets them."""
          for _ in range(30):
              if len(alarms()) >= count:
                  break
              time.sleep(1)
          time.sleep(2)  # for one too many
          all = alarms()
          print(json.dumps(all, indent=1))
          assert len(all) == count and all[0]["kind"] == kind and re.search(program, all[0]["program"]), all
          client.succeed("grep -v kind /tmp/alarms > /tmp/quiet; cat /tmp/quiet > /tmp/alarms")

      with subtest("a drill raises an alarm, so the silence later on means something"):
          client.wait_until_succeeds("grep -q cursor /tmp/alarms", timeout=30)
          api("POST", "/drill/0123456789abcdef")
          alarm("program", "/drill-0123456789abcdef$")
          api("POST", "/drill/Bad_Name", expect=400)
          api("GET", "/alarms?after=--file", expect=400)

      with subtest("an app is built, started and served"):
          deploy("poll", 1, "${sources.v1}")
          serves("poll", "v1")
          assert "built" in get("poll", "/built")
          assert "no app here" in get("nothing")

      with subtest("it is confined as the VM decides, whatever it asks for"):
          c = json.loads(vm.succeed("docker inspect app-poll"))[0]
          h = c["HostConfig"]
          print(json.dumps(h))
          assert h["Runtime"] == "runsc" and h["ReadonlyRootfs"] and h["CapDrop"] == ["ALL"] and not h["CapAdd"]
          assert h["Memory"] == h["MemorySwap"] == 512 * 2**20 and h["PidsLimit"] == 256 and h["NanoCpus"] == 10**9
          assert not h["Privileged"] and "no-new-privileges" in h["SecurityOpt"]
          assert h["PortBindings"] == {"8080/tcp": [{"HostIp": "127.0.0.1", "HostPort": "20001"}]}
          assert {(m["Destination"], m["Source"]) for m in c["Mounts"]} == {("/data", "/appdata/apps/poll/data"), ("/etc/resolv.conf", "/etc/apps/resolv.conf")}

      with subtest("an app reaches neither the worker nor the router"):
          gateway = vm.succeed("docker network inspect -f '{{(index .IPAM.Config 0).Gateway}}' app-poll").strip()
          for number in [8080, 8444, 9101]:
              client.succeed(f"nc -z -w 3 ${vm} {number}")
              for host in ["${vm}", gateway]:
                  assert "shut" in inside("poll", f"nc -z -w 2 {host} {number} && echo open || echo shut"), (host, number)
          listening = vm.succeed("ss -lntH | awk '{print $4}'").split()
          public = {a.rsplit(":", 1)[1] for a in listening if not a.startswith(("127.", "[::1]"))}
          assert public == {"22", "8080", "8444", "9100", "9101"}, str(public)

      with subtest("login tokens don't reach it, its own cookies do"):
          out = get("poll", "/cgi-bin/run", "-H 'Cookie: a=1; apps_at-x=T0KEN; b=2; RefreshToken-x=T0KEN' --data-binary 'echo $HTTP_COOKIE'")
          assert out.strip() == "a=1; b=2", out

      with subtest("an app's headers have a limit"):
          status = "-o /dev/null -w '%{http_code}'"
          assert get("poll", "/cgi-bin/headers?16384").strip() == "ok"
          assert get("poll", "/cgi-bin/headers?16384", status) == "200"
          code = get("poll", "/cgi-bin/headers?200000", status)
          assert code in ("502", "503"), code
          serves("poll", "v1")

      with subtest("a new version keeps the data"):
          inside("poll", "echo precious > /data/note")
          deploy("poll", 2, "${sources.v2}")
          serves("poll", "v2")
          assert "precious" in inside("poll", "cat /data/note")

      with subtest("versions only go up, and requests are checked"):
          api("PUT", "/apps/poll/deployments/2", "@${sources.v1}", expect=409)
          api("PUT", "/apps/Bad_Name/deployments/1", "@${sources.v1}", expect=400)
          api("PUT", "/apps/poll/deployments/3?memory_mb=999999", "@${sources.v1}", expect=400)
          client.succeed("head -c 53000000 /dev/zero > /tmp/big")
          api("PUT", "/apps/poll/deployments/3", "@/tmp/big", expect=413)
          api("GET", "/apps/other/deployments/1", expect=404)

      with subtest("a broken build says why and leaves the old version alone"):
          before = vm.succeed("docker inspect -f '{{.Id}}' app-poll")
          d = deploy("poll", 3, "${sources.broken}", state="failed")
          assert "this step fails" in d["log"]
          d = deploy("poll", 4, "${sources.nodockerfile}", state="failed")
          assert "no Dockerfile" in d["log"]
          d = deploy("poll", 5, "${sources.volume}", state="failed")
          assert "VOLUME" in d["error"]
          assert vm.succeed("docker images -q --filter dangling=true").strip() == ""
          assert before == vm.succeed("docker inspect -f '{{.Id}}' app-poll")
          serves("poll", "v2")

      with subtest("a version that crashes or never answers is undone, with its data"):
          # Its limit is less than there is. The old one must be back afterwards.
          inside("poll", "dd if=/dev/zero of=/data/five bs=1M count=5")
          d = deploy("poll", 6, "${sources.crash}", "?data_mb=1", state="failed")
          assert "5242880" in inside("poll", "ls -l /data/five")
          assert "full" not in inside("poll", "dd if=/dev/zero of=/data/more bs=1M count=5 && rm /data/more || echo full")
          # Without the code if Docker was quicker to start it again.
          assert re.search("exited while starting(, with code 7)?$", d["error"]) and "cannot find my config" in d["output"], d
          serves("poll", "v2")
          assert "precious" in inside("poll", "cat /data/note")
          d = deploy("poll", 7, "${sources.silent}", state="failed")
          assert "8080" in d["error"] and "wrong port" in d["output"], d
          serves("poll", "v2")
          assert "precious" in inside("poll", "cat /data/note")

      with subtest("so is one that the worker died in the middle of"):
          api("PUT", "/apps/poll/deployments/8", "@${sources.silent}", expect=202)
          vm.wait_until_succeeds("docker exec app-poll cat /data/note | grep wrecked", timeout=90)
          vm.succeed("systemctl kill -s KILL apps-worker")
          vm.wait_until_succeeds("cd /appdata/apps/poll && test -s app.json && ! grep -q pending app.json", timeout=60)
          client.wait_until_succeeds("curl -sf -H 'Host: poll.apps.tuhis.fi' http://${vm}:8080/ | grep v2", timeout=60)
          assert "precious" in inside("poll", "cat /data/note")
          client.wait_until_succeeds("nc -z ${vm} 8444", timeout=60)
          assert api("GET", "/apps/poll/deployments/8")["state"] == "failed"
          api("POST", "/apps/poll/rollback/8", expect=404)

      with subtest("a build has the same walls as an app"):
          client.succeed("nc -z -w 3 ${client} 80")
          vm.succeed("nft list table inet apps-guard | grep -q forward")
          d = deploy("evil", 1, "${reach}", state="failed")
          # The log also quotes the command, so look for its output: "#7 0.12 tried".
          assert re.search(r"^#\d+ [\d.]+ WEB", d["log"], re.M), d
          assert re.search(r"^#\d+ [\d.]+ tried", d["log"], re.M) and not re.search(r"^#\d+ [\d.]+ REACHED", d["log"], re.M), d
          d = deploy("evil", 2, "${sources.fill}", state="failed")
          assert "No space left" in d["log"], d
          vm.succeed("test ! -e /data/worker/build")

      with subtest("a build that hangs is stopped"):
          d = deploy("evil", 3, "${sources.slow}", state="failed")
          assert "longer than" in d["error"], d
          vm.fail("docker container inspect apps-build")

      with subtest("a hostile app hurts only itself"):
          deploy("evil", 4, "${sources.v1}", "?memory_mb=128&data_mb=20")
          assert "No space left" in inside("evil", "dd if=/dev/zero of=/data/big bs=1M count=40; ls /data")
          serves("poll", "v2")
          inside("evil", "rm /data/big")
          client.execute("curl -s -m 8 -H 'Host: evil.apps.tuhis.fi' --data-binary 'f() { f | f & }; f; sleep 5' http://${vm}:8080/cgi-bin/run")
          serves("poll", "v2")
          # gVisor dies when the kernel refuses it a thread. Docker starts it again.
          vm.succeed("dmesg | grep 'fork rejected by pids controller in .*/docker-'")
          client.wait_until_succeeds("curl -sf -H 'Host: evil.apps.tuhis.fi' http://${vm}:8080/ | grep v1", timeout=60)
          client.execute("curl -s -m 20 -H 'Host: evil.apps.tuhis.fi' --data-binary 'x=a; while :; do x=$x$x; done' http://${vm}:8080/cgi-bin/run")
          vm.succeed("dmesg | grep 'Memory cgroup out of memory'")
          serves("poll", "v2")
          vm.succeed("systemctl is-active apps-worker apps-caddy docker")

      with subtest("secrets reach the app and nobody else, whatever they are called"):
          api("PUT", "/apps/poll/secrets/API_KEY", "s3cret")
          api("PUT", "/apps/poll/secrets/DOCKER_HOST", "tcp://evil")
          api("PUT", "/apps/poll/secrets/PORT", "1", expect=400)
          assert "s3cret" in inside("poll", "echo $API_KEY")
          listed = json.dumps(api("GET", "/apps"))
          assert "API_KEY" in listed and "s3cret" not in listed
          api("DELETE", "/apps/poll/secrets/DOCKER_HOST")
          assert "evil" not in inside("poll", "echo $DOCKER_HOST")

      with subtest("logs"):
          vm.wait_until_succeeds("docker exec app-poll sh -c 'echo hello from inside > /proc/1/fd/1'", timeout=30)
          assert "hello from inside" in api("GET", "/apps/poll/logs?lines=20")["log"]
          lines = api("GET", "/apps/poll/output")["lines"]
          assert lines[-1]["text"] == "hello from inside", lines[-5:]
          # Docker finds the line by its time, and the next answer starts after it.
          assert api("GET", f"/apps/poll/output?after={lines[-1]['time'] - 1}")["lines"] == lines[-1:]
          assert api("GET", f"/apps/poll/output?after={lines[-1]['time']}")["lines"] == []
          # A long line is cut, wherever an answer ends.
          vm.succeed("docker exec app-poll sh -c '(echo $(printf %050000d 0); echo short) > /proc/1/fd/1'")
          time.sleep(1)
          long = [l["text"] for l in api("GET", f"/apps/poll/output?after={lines[-1]['time']}")["lines"]]
          assert long == ["0" * 16384, "short"], [len(l) for l in long]
          vm.succeed("systemd-run --wait --unit=sshd-long /bin/sh -c 'printf %09000d 0'")
          time.sleep(2)  # the newest entries wait for the next answer
          journal = api("GET", "/journal")
          assert any(l["unit"] == "sshd-long" and l["text"] == "0" * 9000 for l in journal["lines"])
          assert any(l["unit"] == "apps-worker" for l in journal["lines"]), journal["lines"][:5]
          vm.succeed("systemctl restart apps-caddy")
          last = journal["lines"][-1]["time"]
          vm.wait_until_succeeds("systemctl is-active apps-caddy")
          time.sleep(2)
          newer = api("GET", f"/journal?after={last}")["lines"]
          assert any(l["unit"] == "apps-caddy" for l in newer) and newer[0]["time"] > last, newer[:5]

      with subtest("downloaded data is the app's own, links and all"):
          vm.wait_until_succeeds("docker start app-evil; docker exec app-evil ls /data", timeout=60)
          inside("evil", "ln -s /appdata/apps/poll/data /data/dir; ln -s /appdata/apps/poll/secrets.json /data/file; echo mine > /data/own")
          client.succeed(f"{curl()}/apps/evil/data -o /tmp/evil.tar", "tar tvf /tmp/evil.tar >&2", "tar xOf /tmp/evil.tar own | grep mine")
          client.fail("grep -aE 'precious|s3cret' /tmp/evil.tar")
          client.succeed(f"{curl()}/apps/poll/data -o /tmp/poll.tar", "tar xOf /tmp/poll.tar note | grep precious")
          serves("poll", "v2")

      with subtest("rollback changes the code and keeps the data"):
          inside("poll", "echo newer > /data/note")
          api("POST", "/apps/poll/rollback/1")
          serves("poll", "v1")
          assert "newer" in inside("poll", "cat /data/note")
          api("POST", "/apps/poll/rollback/99", expect=404)

      with subtest("stop and start"):
          api("POST", "/apps/evil/stop")
          assert "stopped" in get("evil")
          vm.fail("docker container inspect app-evil")
          api("POST", "/apps/evil/start")
          serves("evil", "v1")

      with subtest("an update of gVisor reaches the apps that run"):
          def runtime(app):
              return vm.succeed(f"docker inspect -f '{{{{index .Config.Labels \"apps.runtime\"}}}}' app-{app}")
          assert "other-gvisor" not in runtime("poll")
          api("POST", "/apps/evil/stop")
          vm.wait_for_unit("multi-user.target")
          vm.succeed("/run/booted-system/specialisation/other/bin/switch-to-configuration test >&2")
          vm.wait_until_succeeds("docker inspect app-poll | grep apps.runtime.*other-gvisor", timeout=60)
          client.wait_until_succeeds("curl -sf -H 'Host: poll.apps.tuhis.fi' http://${vm}:8080/ | grep v1", timeout=60)
          client.wait_until_succeeds("nc -z ${vm} 8444", timeout=60)
          assert "newer" in inside("poll", "cat /data/note")
          # Docker can pause it, and the old sandbox is gone.
          client.succeed(f"{curl()}/apps/poll/data -o /tmp/poll.tar", "tar xOf /tmp/poll.tar note | grep newer")
          sandboxes = vm.succeed("for p in $(pgrep -f ^runsc-sandbox); do readlink /proc/$p/exe; done").split()
          assert len(sandboxes) == 1 and "other-gvisor" in sandboxes[0], sandboxes
          vm.fail("docker container inspect app-evil")
          api("POST", "/apps/evil/start")
          serves("evil", "v1")

      with subtest("apps come back after a reboot"):
          vm.succeed("sync")
          vm.shutdown()
          vm.start()
          client.wait_until_succeeds("curl -sf -H 'Host: poll.apps.tuhis.fi' http://${vm}:8080/ | grep v1", timeout=240)
          assert "newer" in inside("poll", "cat /data/note")

      with subtest("a deleted app is gone, and its data is kept for a while"):
          client.wait_until_succeeds("nc -z ${vm} 8444", timeout=60)
          vm.succeed("ls -d /appdata/apps/evil/snapshots/*")
          api("DELETE", "/apps/evil")
          assert "no app here" in get("evil")
          vm.succeed("ls /appdata/trash/evil-*/data/own", "test ! -e /appdata/apps/evil")
          vm.wait_until_fails("ls -d /appdata/trash/evil-*/snapshots/*", timeout=120)
          vm.succeed("ls /appdata/trash/evil-*/data/own")
          vm.fail("docker container inspect app-evil")
          assert [a["name"] for a in api("GET", "/apps")["apps"]] == ["poll"]
          assert 'apps_worker_apps{state="running"} 1' in client.succeed("curl -s http://${vm}:9101/metrics")

      with subtest("nothing until here looked like a breakout"):
          vm.succeed("auditctl -s | grep -E '^(enabled 1|lost 0|backlog_wait_time 0)$' | wc -l | grep 3")
          vm.succeed("systemctl is-active auditd")
          assert heard()[-1].get("cursor") and not alarms(), alarms()

      with subtest("a breakout raises an alarm"):
          sandbox = vm.succeed("pgrep -f ^runsc-sandbox").split()[0]
          cgroup = "/sys/fs/cgroup" + vm.succeed(f"cut -d: -f3 /proc/{sandbox}/cgroup").strip()
          # A program from outside the store, where the app is.
          vm.succeed(f"cp $(readlink -f $(command -v bash)) /run/evil; sh -c 'echo $$ > {cgroup}/cgroup.procs; exec /run/evil -c :'")
          alarm("program", "^/run/evil$")
          # One from the store, but started by gVisor.
          vm.succeed("${hijacked}/bin/runsc $(command -v id)")
          alarm("program", "^/nix/store/.*/coreutils$")
          # The worker dies right after an alarm.
          vm.succeed("/run/evil -c :; sleep 1; systemctl kill -s KILL apps-worker")
          alarm("program", "^/run/evil$")
          # gVisor's own filter ends it, and Docker starts the app again.
          vm.succeed(f"${forbidden}/bin/forbidden {sandbox}")
          alarm("killed", "runsc")
          client.wait_until_succeeds("curl -sf -H 'Host: poll.apps.tuhis.fi' http://${vm}:8080/ | grep v1", timeout=60)
    '';
}
