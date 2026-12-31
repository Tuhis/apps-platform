# Boots the VM's real modules and publishes apps the way the publisher will: over
# mTLS from another machine. The apps are good, broken and hostile ones.
#
# These are several tests: common.nix says why.
{ pkgs, lib }:
let
  inherit (import ./common.nix { inherit pkgs lib; })
    internet
    certs
    prelude
    vm
    client
    source
    runs
    vectors
    testKeys
    ;

  steps = script: ''
    FROM scratch
    COPY bin /bin
    RUN ["/bin/sh", "-c", "${script}"]
    CMD ["/bin/httpd", "-f", "-p", "8080"]
  '';

  # Stand for the image with Go, and for one that apps run on: names that only the
  # prepared builder can know here, as there is no registry, and layers large
  # enough to be mounted.
  toolchain =
    let
      image =
        text:
        source {
          index = text;
          dockerfile = ''
            FROM scratch
            COPY bin /bin
            COPY www /toolchain
            RUN ["/bin/sh", "-c", "dd if=/dev/zero of=/toolchain/large bs=1M count=20; ln -s index.html /toolchain/link"]
            ENV PREPARED=yes
          '';
        };
    in
    pkgs.runCommand "toolchain.tar.gz" { } ''
      mkdir -p a/go a/node
      tar xzf ${image "from the toolchain"} -C a/go
      printf %s golang:1-test > a/go/name
      tar xzf ${image "from the runtime"} -C a/node
      printf %s node:1-test > a/node/name
      touch a/node/final
      tar czf $out --owner=0 --group=0 -C a .
    '';
  # As the templates for Node and Python: the app runs on the image.
  onRuntime =
    script:
    source {
      dockerfile = ''
        FROM node:1-test
        RUN ["/bin/sh", "-c", "${script}"]
        CMD ["/bin/sh", "-c", "[ $PREPARED = yes ] && exec httpd -f -p 8080 -h /toolchain"]
      '';
    };
  onToolchain =
    name: script:
    source {
      dockerfile = ''
        FROM ${name} AS build
        RUN ["/bin/sh", "-c", "${script}"]
        FROM scratch
        COPY bin /bin
        COPY --from=build /toolchain/index.html /www/
        COPY www/cgi-bin /www/cgi-bin
        CMD ["/bin/httpd", "-f", "-p", "8080", "-h", "/www"]
      '';
    };

  # Values that are sealed for the app todo.
  sealedFor =
    app: revision:
    pkgs.writeText "set.json" (
      builtins.toJSON {
        inherit revision;
        secrets = lib.listToAttrs (
          map (
            v:
            lib.nameValuePair v.name {
              key = vectors.key_id;
              inherit (v) sealed;
            }
          ) (lib.filter (v: v.app == app) vectors.values)
        );
      }
    );

  sources = {
    v1 = source { };
    needy = source {
      dockerfile = runs "";
      start = "[ \"$API_KEY\" = s3cret ] || { echo no key, no app; exit 1; }; exec httpd -f -p 8080 -h /www";
    };
    v2 = source { index = "v2"; };
    broken = source { dockerfile = steps "echo this step fails; exit 3"; };
    nodockerfile = pkgs.runCommand "source.tar.gz" { } "mkdir a; touch a/README; tar czf $out -C a .";
    volume = source {
      dockerfile = "FROM scratch\nCOPY bin /bin\nVOLUME /cache\nCMD [\"/bin/httpd\", \"-f\", \"-p\", \"8080\"]\n";
    };
    # The device file comes first in the image, with much left to read after it.
    device = source {
      dockerfile = steps "busybox mknod /a c 10 229 && dd if=/dev/zero of=/b bs=1M count=100";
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
    #define _GNU_SOURCE
    #include <fcntl.h>
    #include <stdlib.h>
    #include <sys/wait.h>
    #include <unistd.h>
    int main(int argc, char **argv) {
      int p[2]; char c;
      if (pipe2(p, O_CLOEXEC)) return 1;
      if (!fork()) { sleep(1); execv(argv[1], argv + 1); _exit(1); }
      close(p[1]);
      read(p[0], &c, 1); /* until the other program has started */
      return getenv("WAIT") && wait(0) < 0;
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

  # A gVisor of another build, behind the same runsc-output.
  gvisor = pkgs.runCommand "other-gvisor" { } ''
    cp -r --no-preserve=mode ${pkgs.gvisor} $out
    chmod -R +x $out/bin
    sed -i "s|${pkgs.gvisor}|$out|g" $out/bin/runsc
  '';
  other =
    (import ../packages.nix {
      pkgs = pkgs // {
        inherit gvisor;
      };
    }).runscOutput.overrideAttrs
      { pname = "runsc-output-other-gvisor"; };
  failOnce = pkgs.writeText "fail-once.conf" ''
    [Service]
    ExecStartPre=/bin/sh -c 'test -e /run/docker-failed || { touch /run/docker-failed; rm -r /data/docker/runtimes; mkdir /data/docker/runtimes; exit 1; }'
  '';

  test =
    {
      settings ? { },
      script,
    }:
    {
      nodes = {
        vm = {
          imports = [
            vm
            testKeys
            settings
          ];
          # For the test to switch to like comin does.
          system.switch.enable = lib.mkForce true;
          specialisation.other.configuration.virtualisation.docker.daemon.settings.runtimes.runsc.path =
            lib.mkForce "${other}/bin/runsc-output";
          # With an argument, for which Docker writes a script of its own.
          specialisation.scripted.configuration.virtualisation.docker.daemon.settings.runtimes.runsc = {
            path = lib.mkForce "${pkgs.gvisor}/bin/runsc";
            runtimeArgs = [ "--platform=systrap" ];
          };
        };
        inherit client;
      };

      testScript =
        { nodes, ... }:
        let
          at = {
            vm = nodes.vm.networking.primaryIPAddress;
            client = nodes.client.networking.primaryIPAddress;
          };
        in
        ''
          import re

          ${prelude nodes}
          ${words at}
          ${script at}
          ${silence}
        '';
    };

  words =
    { vm, ... }:
    ''
      # Waits for alarms from the start: whatever isn't an attack must pass without one.
      client.succeed("systemd-run --unit=listen ${listen} --cacert ${certs}/ca.crt --cert ${certs}/apps-publisher.crt --key ${certs}/apps-publisher.key --connect-to apps-worker:8444:${vm}:8444 https://apps-worker:8444/v1/alarms")

      def heard():
          return [json.loads(l) for l in client.succeed("cat /tmp/alarms").splitlines() if l.endswith("}")]

      expected = 0

      def alarms():
          return [l for l in heard() if "kind" in l][expected:]

      def alarm(kind, program, count=1):
          """Waits for the alarms, which alarms() then leaves out."""
          global expected
          for _ in range(100):
              if len(alarms()) >= count:
                  break
              time.sleep(0.3)
          time.sleep(2)  # for one too many
          all = alarms()
          print(json.dumps(all, indent=1))
          assert len(all) == count and all[0]["kind"] == kind and re.search(program, all[0]["program"]), all
          expected += count

      with subtest("a drill raises an alarm, so the silence later on means something"):
          client.wait_until_succeeds("grep -q cursor /tmp/alarms", timeout=30)
          api("POST", "/drill/0123456789abcdef")
          alarm("program", "/drill-0123456789abcdef$")
          api("POST", "/drill/Bad_Name", expect=400)
          api("GET", "/alarms?after=--file", expect=400)
    '';

  # The end of every test here.
  silence = ''
    with subtest("nothing until here looked like a breakout"):
        vm.succeed("auditctl -s | grep -E '^(enabled 1|lost 0|backlog_wait_time 0)$' | wc -l | grep 3")
        vm.succeed("systemctl is-active auditd")
        assert heard()[-1].get("cursor") and not alarms(), alarms()
  '';
in
{
  worker-deploys = test {
    # How long an app that never answers is waited for, and how often the worker
    # looks for one that is gone.
    settings.apps.worker.settings = {
      StartTimeout = lib.mkForce "10s";
      SettleEvery = "5s";
    };
    script =
      { vm, client }:
      ''
        with subtest("only the publisher's certificate gets in"):
            assert api("GET", "/apps")["apps"] == []
            client.fail(f"{curl(None)}/apps")
            client.fail(f"{curl('someone-else')}/apps")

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
            assert h["Memory"] == h["MemorySwap"] == 576 * 2**20 and h["PidsLimit"] == 256 and h["NanoCpus"] == 10**9
            # The limit itself is on its slice. The kernel's is an eighth above it.
            assert vm.succeed("cat /sys/fs/cgroup/apps.slice/*.slice/*-a1001.slice/memory.high").strip() == str(512 * 2**20)
            assert not h["Privileged"] and "no-new-privileges" in h["SecurityOpt"]
            assert h["PortBindings"] == {"8080/tcp": [{"HostIp": "127.0.0.1", "HostPort": "20001"}]}
            assert {(m["Destination"], m["Source"]) for m in c["Mounts"]} == {("/data", "/appdata/apps/poll/data"), ("/etc/resolv.conf", "/etc/apps/resolv.conf")}

        with subtest("an app reaches neither the worker nor the router"):
            gateway = vm.succeed("docker network inspect -f '{{(index .IPAM.Config 0).Gateway}}' app-poll").strip()
            hosts = [(host, number) for number in [8080, 8444, 9101] for host in ["${vm}", gateway]]
            for number in [8080, 8444, 9101]:
                client.succeed(f"nc -z -w 3 ${vm} {number}")
            # All at the same time, beside one that it reaches: its own server.
            tries = " ".join(f"(nc -z -w 2 {host} {number} && echo open {host} {number} || echo shut) &" for host, number in hosts)
            out = inside("poll", f"{tries} (nc -z -w 2 127.0.0.1 8080 && echo reached) & wait").splitlines()
            assert sorted(out) == ["reached"] + ["shut"] * len(hosts), out
            listening = vm.succeed("ss -lntH | awk '{print $4}'").split()
            public = {a.rsplit(":", 1)[1] for a in listening if not a.startswith(("127.", "[::1]"))}
            assert public == {"22", "8080", "8444", "9100", "9101"}, str(public)

        with subtest("login tokens don't reach it, its own cookies do"):
            out = get("poll", "/cgi-bin/run", "-H 'Cookie: a=1; apps_at-x=T0KEN; b=2; RefreshToken-x=T0KEN' --data-binary 'echo $HTTP_COOKIE'")
            assert out.strip() == "a=1; b=2", out

        with subtest("an app's headers have a limit"):
            status = "-o /dev/null -w '%{http_code}'"
            assert get("poll", "/cgi-bin/headers?12288").strip() == "ok"
            assert get("poll", "/cgi-bin/headers?12288", status) == "200"
            for n in [16384, 200000]:
                code = get("poll", f"/cgi-bin/headers?{n}", status)
                assert code in ("502", "503"), (n, code)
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
            d = deploy("odd", 1, "${sources.device}", state="failed")
            assert "device file" in d["error"], d
            api("DELETE", "/apps/odd")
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

        api("PUT", "/apps/todo/secrets", "@${sealedFor "todo" 2}")
        deploy("todo", 1, "${sources.needy}")
        with subtest("apps come back after a reboot"):
            vm.succeed("sync")
            vm.shutdown()
            vm.start()
            client.wait_until_succeeds("curl -sf -H 'Host: poll.apps.tuhis.fi' http://${vm}:8080/ | grep v2", timeout=240)
            assert "precious" in inside("poll", "cat /data/note")
            # Nobody has talked to the worker since. A new container needs the key.
            vm.wait_until_succeeds("systemctl is-active apps-worker", timeout=120)
            vm.succeed("docker rm -f app-todo")
            client.wait_until_succeeds("curl -sf -H 'Host: todo.apps.tuhis.fi' http://${vm}:8080/ | grep v1", timeout=120)
            assert "s3cret" in inside("todo", "echo $API_KEY")
      '';
  };

  worker-toolchain = test {
    settings.apps.worker.settings = {
      SettleEvery = "2s";
      Toolchain = {
        source = "${toolchain}";
        refresh = "1h";
      };
    };
    script = { vm, ... }: ''
      ready = "docker images -q apps-builder-ready"
      # Everything that builds begin with, as the container of a build sees it.
      sums = "docker run --rm --network none --entrypoint /bin/sh $(docker images -q apps-builder-ready) -c 'cd /ready && find . -type f | sort | xargs sha256sum; ls -lR' | sha256sum"

      with subtest("the worker prepares the builder"):
          vm.wait_until_succeeds(f"test -n \"$({ready})\"", timeout=180)
          vm.succeed("journalctl -u apps-worker | grep 'prepared the builder'")
          before = vm.succeed(sums)

      with subtest("a build gets the image without a registry, and only that one"):
          d = deploy("poll", 1, "${onToolchain "golang:1-test" "test -s /toolchain/large && cat /toolchain/link"}")
          serves("poll", "from the toolchain")
          assert "Building without" not in d["log"], d
          d = deploy("other", 1, "${onToolchain "golang:2-test" "true"}", state="failed")
          assert "golang:2-test" in d["log"], d

      with subtest("an app runs on a prepared image"):
          d = deploy("runtime", 1, "${onRuntime "test -s /toolchain/large"}")
          serves("runtime", "from the runtime")
          assert "Building without" not in d["log"], d

      with subtest("one build uses both images"):
          deploy("runtime", 2, "${
            source {
              dockerfile = ''
                FROM golang:1-test AS build
                FROM node:1-test
                COPY --from=build /toolchain/index.html /toolchain/index.html
                CMD ["/bin/httpd", "-f", "-p", "8080", "-h", "/toolchain"]
              '';
            }
          }")
          serves("runtime", "from the toolchain")

      with subtest("the time that a build took is among the metrics"):
          metrics = client.succeed("curl -s http://${vm}:9101/metrics")
          assert 'apps_app_builds_total{app="runtime",result="good"} 2' in metrics, metrics
          assert 'apps_app_builds_total{app="other",result="failed"} 1' in metrics, metrics
          line = next(l for l in metrics.splitlines() if l.startswith('apps_app_last_deployment_seconds{app="runtime",phase="build"}'))
          assert 0 < float(line.split()[-1]) < 60, line

      with subtest("a build can change its own copy, and not the next one's"):
          deploy("evil2", 1, "${onRuntime "echo poisoned > /toolchain/index.html; echo poisoned > /toolchain/new; rm /toolchain/large"}")
          serves("evil2", "poisoned")
          deploy("runtime", 3, "${onRuntime "test -s /toolchain/large && test ! -e /toolchain/new"}")
          serves("runtime", "from the runtime")
          deploy("evil", 1, "${onToolchain "golang:1-test" "echo poisoned > /toolchain/index.html; echo poisoned > /toolchain/new; rm /toolchain/large"}")
          serves("evil", "poisoned")
          deploy("poll", 2, "${onToolchain "golang:1-test" "test -s /toolchain/large && test ! -e /toolchain/new"}")
          serves("poll", "from the toolchain")
          assert before == vm.succeed(sums)

      with subtest("a build without it works as before"):
          deploy("poll", 3, "${sources.v2}")
          serves("poll", "v2")

      with subtest("a prepared builder that is broken only makes builds slower"):
          name = vm.succeed("docker images --format '{{.Repository}}:{{.Tag}}' apps-builder-ready").strip()
          # A file can't be mounted where a layer belongs.
          vm.succeed(f"docker tag {name} good:1 && docker create --name breaks {name} && touch /tmp/bad && docker cp /tmp/bad breaks:/ready/layers/bad && docker commit breaks {name} && docker rm breaks")
          d = deploy("other", 2, "${sources.v2}")
          assert "Building without" in d["log"], d
          serves("other", "v2")
          vm.succeed(f"docker tag good:1 {name} && docker rmi good:1")

      with subtest("without a prepared builder, builds still work, and it comes back"):
          old = vm.succeed(ready)
          vm.succeed("docker rmi $(docker images --format '{{.Repository}}:{{.Tag}}' apps-builder-ready)")
          deploy("poll", 4, "${sources.v1}")
          serves("poll", "v1")
          vm.wait_until_succeeds(f"test -n \"$({ready})\"", timeout=180)
          assert old != vm.succeed(ready)
          deploy("poll", 5, "${onToolchain "golang:1-test" "true"}")
          serves("poll", "from the toolchain")
          vm.fail("docker container inspect apps-build")
          vm.fail("docker container inspect apps-builder-ready")
          vm.succeed("test ! -e /data/worker/build")
    '';
  };

  worker-secrets = test {
    # What is waited for here.
    settings.apps.worker.settings = {
      BuildTimeout = lib.mkForce "25s";
      SettleEvery = "5s";
    };
    script =
      { vm, client }:
      let
        # The address is only known here.
        reach = pkgs.runCommand "source.tar.gz" { } ''
          mkdir a && tar xzf ${sources.reach} -C a
          sed -i 's/CLIENT/${client}/' a/Dockerfile
          tar czf $out --owner=0 --group=0 -C a .
        '';
      in
      ''
        deploy("poll", 1, "${sources.v2}")
        inside("poll", "echo precious > /data/note")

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
            vm.wait_until_succeeds("grep '\"kind\":\"memory\"' /appdata/apps/evil/events.json", timeout=60)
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

        with subtest("sealed secrets are there before the first deploy, and only for their app"):
            assert api("GET", "/apps")["secret_keys"] == ["${vectors.key_id}"]
            vm.succeed("apps-check-key ${vectors.public_key}")
            deploy("needy", 1, "${sources.needy}", state="failed")
            assert api("PUT", "/apps/todo/secrets", "@${sealedFor "todo" 2}") == {"revision": 2, "started": True}
            deploy("todo", 1, "${sources.needy}")
            assert "s3cret" in inside("todo", "echo $API_KEY")
            api("PUT", "/apps/needy/secrets", "@${sealedFor "todo" 3}", expect=400)
            api("PUT", "/apps/todo/secrets", "@${sealedFor "todo" 1}", expect=409)
            api("PUT", "/apps/todo/secrets/API_KEY", "other", expect=409)
            # poll's aren't sealed yet, and must not get lost.
            api("PUT", "/apps/poll/secrets", "@${pkgs.writeText "none.json" ''{"revision": 1, "secrets": {}}''}", expect=409)
            assert "s3cret" not in vm.succeed("cat /appdata/apps/todo/*.json")
            assert "s3cret" not in vm.succeed("journalctl -u apps-worker") + json.dumps(api("GET", "/apps"))
            api("DELETE", "/apps/needy")

        with subtest("without the key, what runs stays up and nothing starts without its secrets"):
            # Setting the same again and restarting the worker replace no container.
            before = vm.succeed("docker inspect -f '{{.Id}}' app-poll app-todo")
            api("PUT", "/apps/todo/secrets", "@${sealedFor "todo" 2}")
            vm.succeed("systemctl restart apps-worker")
            client.wait_until_succeeds("nc -z ${vm} 8444", timeout=60)
            assert before == vm.succeed("docker inspect -f '{{.Id}}' app-poll app-todo")
            vm.succeed("mv /run/apps-secret-keys /run/away", "systemctl restart apps-worker")
            client.wait_until_succeeds("nc -z ${vm} 8444", timeout=60)
            serves("todo", "v1")
            assert before == vm.succeed("docker inspect -f '{{.Id}}' app-poll app-todo")
            assert "no key" in [a for a in api("GET", "/apps")["apps"] if a["name"] == "todo"][0]["secrets_error"]
            assert "no key" in api("POST", "/apps/todo/start", expect=412)["error"]
            serves("todo", "v1")
            vm.succeed("docker rm -f app-todo app-evil")
            # evil, which has no secrets, shows that the worker has been there.
            vm.wait_until_succeeds("docker container inspect app-evil", timeout=120)
            vm.wait_until_succeeds("journalctl -u apps-worker | grep 'app=todo.*no key'", timeout=30)
            vm.fail("docker container inspect app-todo")
            vm.succeed("mv /run/away /run/apps-secret-keys")
            client.wait_until_succeeds("curl -sf -H 'Host: todo.apps.tuhis.fi' http://${vm}:8080/ | grep v1", timeout=120)
      '';
  };

  worker-updates = test {
    script =
      { vm, client }:
      ''
        api("PUT", "/apps/todo/secrets", "@${sealedFor "todo" 2}")
        deploy_all(("poll", 1, "${sources.v1}", ""), ("evil", 1, "${sources.v1}", ""), ("todo", 1, "${sources.needy}", ""))
        inside("poll", "echo newer > /data/note")

        with subtest("an update of gVisor reaches the apps that run"):
            def runtime(app):
                return vm.succeed(f"docker inspect -f '{{{{index .Config.Labels \"apps.runtime\"}}}}' app-{app}")
            def kept(container):
                """What Nix keeps in the store because this container needs it."""
                name = vm.succeed(f"docker inspect -f '{{{{.Id}}}}' {container}").strip()
                return vm.succeed(f"nix-store --gc --print-roots | grep {name} || true").strip()
            def stopped_cleanly(since):
                """Docker's signals reached what it stopped, and nothing was left behind."""
                log = vm.succeed(f"journalctl -u docker --since @{since.strip()}")
                assert "Starting" in log and "failed to exit within" not in log and "fork/exec" not in log, log
            assert "other-gvisor" not in runtime("poll")
            since = vm.succeed("date +%s")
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
            assert len(sandboxes) == 2 and all("other-gvisor" in s for s in sandboxes), sandboxes  # poll and todo
            vm.fail("docker container inspect app-evil")
            stopped_cleanly(since)
            api("POST", "/apps/evil/start")
            serves("evil", "v1")

        # The worker has replaced its own by the time one could look, so this one
        # was started by hand.
        with subtest("Docker controls what it started before its runtime changed"):
            for config in ["scripted", "other"]:
                since = vm.succeed("date +%s")
                vm.succeed(
                    "rm -rf /tmp/out && mkdir /tmp/out",
                    "docker run -d --name by-hand --network app-poll -v /tmp/out:/out apps/poll:1 "
                    "sh -c 'trap \"echo stopped > /out/end; exit\" TERM; echo started > /out/end; while :; do sleep 1; done'",
                )
                vm.wait_until_succeeds("grep started /tmp/out/end", timeout=60)
                before = runtime("poll")
                root = kept("by-hand")
                print(root)
                if config == "scripted":
                    assert "runsc-output-other-gvisor" in root, root
                    vm.succeed(f"/run/booted-system/specialisation/{config}/bin/switch-to-configuration test >&2")
                else:
                    # Docker's first start with the new runtime ends after it has emptied
                    # its directory, and systemd starts it once more.
                    vm.succeed("ls /data/docker/runtimes/* >&2")
                    vm.succeed("mkdir -p /run/systemd/system/docker.service.d", "cp ${failOnce} /run/systemd/system/docker.service.d/zz-fail-once.conf", "systemctl daemon-reload")
                    vm.execute(f"/run/booted-system/specialisation/{config}/bin/switch-to-configuration test >&2")
                    vm.wait_for_unit("docker.service", timeout=120)
                    vm.succeed("test -e /run/docker-failed")
                    vm.wait_for_unit("apps-worker.service", timeout=60)
                vm.wait_until_succeeds(f"test \"$(docker inspect -f '{{{{index .Config.Labels \"apps.runtime\"}}}}' app-poll)\" != {before.strip()}", timeout=90)
                vm.succeed("docker pause by-hand", "docker unpause by-hand", "docker stop -t 20 by-hand", "grep stopped /tmp/out/end", "docker rm by-hand")
                assert root == "" or root.split()[0] not in vm.succeed("nix-store --gc --print-roots")
                client.wait_until_succeeds("curl -sf -H 'Host: poll.apps.tuhis.fi' http://${vm}:8080/ | grep v1", timeout=60)
                client.wait_until_succeeds("nc -z ${vm} 8444", timeout=60)
                client.succeed(f"{curl()}/apps/poll/data -o /tmp/poll.tar", "tar xOf /tmp/poll.tar note | grep newer")
                stopped_cleanly(since)
            vm.succeed("test $(pgrep -fc 'containerd-shim-runc-v[2] ') = $(docker ps -q | wc -l)")
      '';
  };

  worker-records = test {
    settings.apps.worker.settings = {
      SettleEvery = "5s";
    };
    script =
      { vm, client }:
      ''
        api("PUT", "/apps/todo/secrets", "@${sealedFor "todo" 2}")
        deploy_all(("poll", 1, "${sources.v1}", ""), ("evil", 1, "${sources.v1}", ""), ("todo", 1, "${sources.needy}", ""))
        # The second one of each makes a copy of its data.
        deploy_all(("poll", 2, "${sources.v2}", ""), ("evil", 2, "${sources.v1}", ""))
        api("PUT", "/apps/poll/secrets/API_KEY", "s3cret")
        inside("poll", "echo precious > /data/note")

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
            inside("evil", "ln -s /appdata/apps/poll/data /data/dir; ln -s /appdata/apps/poll/secrets.json /data/file; ln -s /run/apps-secret-keys /data/keys; ln -s /run/apps-secret-keys/current /data/key; echo mine > /data/own")
            vm.succeed("grep -q '${vectors.private_key}' /run/apps-secret-keys/current")
            assert "nothing" in inside("evil", "cat /data/key /data/keys/current /run/apps-secret-keys/current || echo nothing")
            client.succeed(f"{curl()}/apps/evil/data -o /tmp/evil.tar", "tar tvf /tmp/evil.tar >&2", "tar xOf /tmp/evil.tar own | grep mine")
            client.fail("grep -aE 'precious|s3cret' /tmp/evil.tar", "grep -aF '${vectors.private_key}' /tmp/evil.tar")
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

        with subtest("a deleted app is gone, and its data is kept for a while"):
            client.wait_until_succeeds("nc -z ${vm} 8444", timeout=60)
            vm.succeed("ls -d /appdata/apps/evil/snapshots/*")
            api("DELETE", "/apps/evil")
            assert "no app here" in get("evil")
            vm.succeed("ls /appdata/trash/evil-*/data/own", "test ! -e /appdata/apps/evil")
            vm.wait_until_fails("ls -d /appdata/trash/evil-*/snapshots/*", timeout=120)
            vm.succeed("ls /appdata/trash/evil-*/data/own")
            vm.fail("docker container inspect app-evil")
            vm.succeed("ls /appdata/apps/todo/sealed.json /appdata/apps/poll/secrets.json")
            api("DELETE", "/apps/todo")
            vm.succeed("ls -d /appdata/trash/todo-*/data")
            vm.fail("find /appdata/trash -name '*secrets.json' -o -name 'sealed.json' -o -name '.tmp-*' | grep .")
            assert [a["name"] for a in api("GET", "/apps")["apps"]] == ["poll"]
            assert 'apps_worker_apps{state="running"} 1' in client.succeed("curl -s http://${vm}:9101/metrics")

        with subtest("the journal has every program of a flood"):
            before = int(vm.succeed("journalctl _AUDIT_TYPE=1300 -o cat --no-pager | grep -c 'comm=\"true\"' || true"))
            vm.succeed("seq 5000 | xargs -P 16 -n 1 $(command -v true)")
            vm.wait_until_succeeds(f"test $(journalctl _AUDIT_TYPE=1300 -o cat --no-pager | grep -c 'comm=\"true\"') = {before + 5000}", timeout=60)

        # This ends what had to pass without an alarm.
        with subtest("nothing until here looked like a breakout"):
            vm.succeed("auditctl -s | grep -E '^(enabled 1|lost 0|backlog_wait_time 0)$' | wc -l | grep 3")
            vm.succeed("systemctl is-active auditd")
            assert heard()[-1].get("cursor") and not alarms(), alarms()

        with subtest("a breakout raises an alarm"):
            sandbox = vm.succeed("pgrep -f ^runsc-sandbox").split()[0]
            cgroup = "/sys/fs/cgroup" + vm.succeed(f"cut -d: -f3 /proc/{sandbox}/cgroup").strip()
            # A program from outside the store, where the app is.
            # The shell waits, so that it was looked at itself before it goes there.
            vm.succeed(f"cp $(readlink -f $(command -v bash)) /run/evil; sh -c 'sleep 2; echo $$ > {cgroup}/cgroup.procs; exec /run/evil -c :'")
            alarm("program", "^/run/evil$")
            # One from the store, but started by gVisor.
            vm.succeed("WAIT=1 ${hijacked}/bin/runsc $(command -v id)")
            alarm("program", "^/nix/store/.*/coreutils$")
            # And one whose parent ends as soon as it has started.
            vm.succeed("${hijacked}/bin/runsc $(command -v id) >/dev/null 2>&1")
            alarm("program", "^/nix/store/.*/coreutils$")
            # One from the store too, among an app's processes, with an innocent parent.
            vm.succeed(f"sh -c 'sleep 2; echo $$ > {cgroup}/cgroup.procs; exec sleep 5'")
            alarm("program", "^/nix/store/.*/coreutils$")
            # The worker dies right after an alarm.
            vm.succeed("/run/evil -c :; sleep 1; systemctl kill -s KILL apps-worker")
            alarm("program", "^/run/evil$")
            # gVisor's own filter ends it, and Docker starts the app again.
            vm.succeed(f"${forbidden}/bin/forbidden {sandbox}")
            alarm("killed", "gvisor")
            client.wait_until_succeeds("curl -sf -H 'Host: poll.apps.tuhis.fi' http://${vm}:8080/ | grep v1", timeout=60)
      '';
  };
}
