# What one app may take of the network, of visitors' requests and of Docker's
# output (docs/07-resource-limits.md, D8 to D10). As in limits.nix, a quiet app is
# timed alone, beside a loud one, beside it with the limit taken away, and with
# the limit back, all in one run. What the loud app gets is counted by others.
{ pkgs, lib, ... }:
let
  inherit (import ./common.nix { inherit pkgs lib; })
    prelude
    vm
    client
    internet
    ;

  load = pkgs.buildGoModule {
    name = "load";
    src = ./load;
    vendorHash = null;
    env.CGO_ENABLED = 0;
  };
  app = pkgs.runCommand "source.tar.gz" { } ''
    mkdir a && cp ${load}/bin/load a/
    printf 'FROM scratch\nCOPY load /load\nCMD ["/load"]\n' > a/Dockerfile
    tar czf $out --owner=0 --group=0 -C a .
  '';
in
{
  name = "network-limits";
  nodes = {
    vm = {
      imports = [ vm ];
      environment.systemPackages = [ pkgs.conntrack-tools ];
    };
    client = {
      imports = [ client ];
      environment.systemPackages = [ load ];
      # Port 80 is the peer's here.
      services.nginx.enable = lib.mkForce false;
      systemd.services.peer = {
        wantedBy = [ "multi-user.target" ];
        serviceConfig = {
          ExecStart = "${load}/bin/load peer";
          LimitNOFILE = 65536;
        };
      };
    };
  };

  testScript =
    { nodes, ... }:
    let
      visited = "${nodes.vm.networking.primaryIPAddress}:8080";
      worker = "${nodes.vm.networking.primaryIPAddress} 8444";
    in
    ''
      ${prelude nodes}
      def ask(app, path, extra=""):
          return client.succeed(f"curl -sS -m 120 {extra} -H 'Host: {app}.apps.tuhis.fi' {shlex.quote('http://${visited}' + path)}", timeout=150)

      def back(app):
          client.wait_until_succeeds(f"curl -sf -m 5 -H 'Host: {app}.apps.tuhis.fi' http://${visited}/ | grep ok", timeout=180)

      def events(app):
          """What the worker knows once it has looked again."""
          before = api("GET", "/usage")["at"]
          for _ in range(90):
              u = api("GET", "/usage")
              if u["at"] > before:
                  return next(a for a in u["apps"] if a["name"] == app)["events"]
              time.sleep(1)
          raise Exception("the worker doesn't look")

      def probe():
          out = client.succeed("load probe http://${visited}/cpu quiet.apps.tuhis.fi 8 fresh", timeout=120)
          return json.loads(out)

      def compare(what, loud, stop, limit):
          """The four steps. loud() starts the load and stop() ends it."""
          took = {}
          for step in ["alone", "beside", "without", "back"]:
              if step in ("without", "back"):
                  limit(step == "back")
              if step != "alone":
                  loud()
              took[step] = probe()
              if step != "alone":
                  stop()
          print(f"RESULT {what}: {json.dumps(took)}")
          for step in ["beside", "back"]:
              assert took[step]["failed"] == 0, (what, step, took)
              assert took[step]["p95"] <= 3 * took["alone"]["p95"], (what, step, took)
          worse = took["without"]
          assert worse["failed"] > 0 or worse["p95"] >= 2 * took["beside"]["p95"], (what, took)

      def network_limits(on):
          vm.succeed("systemctl reload apps-network-limits" if on else "nft delete table inet apps-limits")

      def peer():
          return json.loads(client.succeed("curl -s -m 20 http://127.0.0.1:9000/"))

      def background(command, out="/tmp/load"):
          client.succeed(f"systemd-run --collect -p LimitNOFILE=65536 -p StandardOutput=truncate:{out} --unit=load-$(date +%s%N) {command}")

      def quieten():
          client.succeed("systemctl stop 'load-*'")

      def transfer(what):
          path = f"/transfer?to=${internet}:80&n=16&seconds=100&what={what}"
          background(f"$(command -v curl) -sS -m 110 -o /dev/null -H 'Host: loud.apps.tuhis.fi' {shlex.quote('http://${visited}' + path)}")
          time.sleep(4)

      def tracked(app):
          """How many connections the app opened that the kernel knows, by state."""
          ip = vm.succeed(f"docker inspect -f '{{{{range .NetworkSettings.Networks}}}}{{{{.IPAddress}}}}{{{{end}}}}' app-{app}").strip()
          states = vm.succeed(f"conntrack -L -p tcp -s {ip} 2>/dev/null | awk '{{print $4}}'").split()
          return {s: states.count(s) for s in sorted(set(states))}

      def settled(app):
          """Waits until none of them counts as open."""
          begin, last = time.monotonic(), None
          while time.monotonic() - begin < 150:
              now = tracked(app)
              if now != last:
                  print(f"RESULT {app}'s connections after {time.monotonic() - begin:.0f} s: {now}")
                  last = now
              if not set(now) - {"TIME_WAIT", "CLOSE"}:
                  return
              time.sleep(1)
          raise Exception(f"{app} still has connections: {last}")

      def leave():
          quieten()
          back("loud")

      def clean():
          """Puts back what a case that failed may have left."""
          if not failures:
              return
          quieten()
          vm.succeed(
              "tc qdisc del dev eth1 root 2>/dev/null || true",
              "systemctl restart apps-caddy",
              "systemctl start apps-worker",
              timeout=120,
          )
          client.wait_until_succeeds("nc -z ${worker}", timeout=180)
          for app in ["quiet", "loud"]:
              back(app)
          ask("loud", "/disconnect")
          network_limits(True)

      deploy("quiet", 1, "${app}", "?owner=7")
      deploy("loud", 1, "${app}", "?owner=8")

      with case("an app sends, receives and answers at its speed"):
          clean()
          for what, counter in [("take", "taken"), ("give", "given")]:
              transfer(what)
              before, begin = peer()[counter], time.monotonic()
              time.sleep(8)
              speed = (peer()[counter] - before) / (time.monotonic() - begin) / 1e6
              quieten()
              print(f"RESULT the peer {what}s {speed:.1f} MB/s")
              assert 4 < speed < 14, speed
          speed = float(ask("loud", "/big?mb=80", "-o /dev/null -w '%{speed_download}'")) / 1e6
          print(f"RESULT a visitor gets {speed:.1f} MB/s")
          assert 4 < speed < 15, speed

      # The uplink is finite and has a queue, as a real one.
      with case("the quiet app beside one that sends"):
          clean()
          vm.succeed("tc qdisc add dev eth1 root tbf rate 200mbit burst 256k limit 8m")
          compare("sending", lambda: transfer("take"), quieten, network_limits)
          vm.succeed("tc qdisc del dev eth1 root")

      def connect(n=1500):
          return int(ask("loud", f"/connect?to=${internet}:80&n={n}"))

      with case("an app has 512 connections open, and a firewall reload changes nothing"):
          clean()
          events("loud")
          # What the case before opened may take a while to end.
          settled("loud")
          n = connect()
          print(f"RESULT {n} connections open, {peer()['open']} at the peer, {tracked('loud')}")
          assert n == 512, n
          assert peer()["open"] == 512
          vm.succeed("systemctl reload nftables")
          assert ask("loud", "/alive").strip() == "512"
          assert connect(20) == 512
          assert ["connections", 512] in [[e["kind"], e["value"]] for e in events("loud")]
          ask("loud", "/disconnect")
          assert connect(20) == 20  # closed ones make room
          ask("loud", "/disconnect")
          assert events("quiet") == []

      def refused():
          return int(vm.succeed("nft -j list set inet apps-limits refused | jq '[.. | .packets? // empty] | add // 0'"))

      # The quiet app doesn't notice the others' connections on a runner, with the
      # limit or without, so the control is how many there are.
      with case("the quiet app beside one that connects"):
          clean()
          assert vm.succeed("sysctl -n net.netfilter.nf_conntrack_max").strip() == "524288"
          took = {"alone": probe()}
          for step, limited in [("beside", True), ("without", False), ("back", True)]:
              if step != "beside":
                  network_limits(limited)
              before = refused() if limited else 0
              n = connect()
              took[step] = probe()
              more = refused() - before if limited else 0
              ask("loud", "/disconnect")
              client.wait_until_succeeds("curl -s -m 20 http://127.0.0.1:9000/ | grep '\"open\":0'", timeout=60)
              settled("loud")
              print(f"RESULT connecting, {step}: {n} open, {more} refused")
              if limited:
                  assert n == 512 and more > 0, (step, n, more)
              else:
                  assert n > 1000, n
          print(f"RESULT connecting: {json.dumps(took)}")
          for step in ["beside", "back"]:
              assert took[step]["failed"] == 0 and took[step]["p95"] <= 3 * took["alone"]["p95"], (step, took)

      def stay(n, kind="plain", app="loud"):
          out = f"/tmp/stay-{app}"
          client.succeed(f"rm -f {out}")
          background(f"$(command -v load) stay ${visited} {app}.apps.tuhis.fi {n} {kind}", out)
          client.wait_until_succeeds(f"test -s {out}", timeout=120)
          return json.loads(client.succeed(f"cat {out}"))

      with case("an app has 100 requests at a time, of any kind"):
          clean()
          events("loud")
          threads = int(vm.succeed("nproc"))
          for kind, status in [("plain", "200"), ("websocket", "101")]:
              got = stay(160, kind)
              # Caddy looks for room first and counts then, so of those that arrive at
              # the same moment, one for each of its threads may be too many.
              assert set(got) == {status, "503"} and sum(got.values()) == 160, got
              assert 100 <= got[status] <= 100 + threads, got
              assert "busy" in ask("loud", "/")
              assert "ok" in ask("quiet", "/")
              leave()
          turned = sum(e["value"] for e in events("loud") if e["kind"] == "requests")
          assert turned >= 122 - 2 * threads, turned
          assert events("quiet") == []

      with case("an app's headers have a limit, and Caddy goes on"):
          clean()
          pid = vm.succeed("systemctl show -P MainPID apps-caddy")
          assert ask("loud", "/headers?n=12288").strip() == "ok"
          assert ask("loud", "/headers?n=17408", "-o /dev/null -w '%{http_code}'") == "503"
          many = "seq 60 | xargs -P 60 -I{} curl -s -m 30 -o /dev/null -w '%{http_code}\\n' -H 'Host: loud.apps.tuhis.fi' http://${visited}/headers"
          got = client.succeed(many + " || true", timeout=120).split()
          print(f"RESULT endless headers: {set(got)}, Caddy's peak is {vm.succeed('systemctl show -P MemoryPeak apps-caddy').strip()}")
          assert got == ["503"] * 60, got
          assert "ok" in ask("quiet", "/")
          assert ask("loud", "/headers?n=12288").strip() == "ok"
          assert vm.succeed("systemctl show -P MainPID apps-caddy") == pid

      def caddy(what):
          return int(vm.succeed(f"systemctl show -P {what} apps-caddy"))

      with case("Caddy has room for a person's five apps at the limit of requests and headers"):
          clean()
          five = ["loud"] + [f"loud{i}" for i in range(2, 6)]
          for app in five[1:]:
              deploy(app, 1, "${app}", "?owner=8")
          pid = caddy("MainPID")
          for i in range(3):
              for app in five:
                  got = stay(100, "headers", app)
                  assert got == {"200": 100}, (app, got)
              for app in five:
                  assert "busy" in ask(app, "/")
              assert "ok" in ask("quiet", "/")
              print(f"RESULT five apps' headers held: Caddy has {caddy('MemoryCurrent') >> 20} MB, its peak is {caddy('MemoryPeak') >> 20} of {caddy('MemoryMax') >> 20} MB")
              leave()
              time.sleep(2)  # the other four have no request left either
          assert caddy("MainPID") == pid
          assert caddy("MemoryPeak") < caddy("MemoryMax")
          for app in five[1:]:
              api("DELETE", f"/apps/{app}")

      # The worker sends Caddy its config every minute, so it rests while Caddy has
      # another.
      def request_limit(on):
          caddy = "curl -sf -m 20 --unix-socket /run/apps-caddy/admin.sock"
          if on:
              vm.succeed("systemctl start apps-worker")
              vm.wait_until_succeeds(f"{caddy} http://127.0.0.1/config/ | grep max_requests", timeout=180)
          else:
              vm.succeed(
                  "systemctl stop apps-worker",
                  "jq 'walk(if type == \"object\" then del(.max_requests) else . end)' /var/lib/apps-caddy/config.json > /tmp/free.json",
                  f"{caddy} -H 'Content-Type: application/json' http://127.0.0.1/load --data-binary @/tmp/free.json",
              )

      # Caddy may have fewer files open here, so that 1000 requests are many.
      with case("the quiet app beside one that never ends an answer"):
          clean()
          vm.succeed("prlimit --pid $(systemctl show -P MainPID apps-caddy) --nofile=1200:1200")
          compare("answering slowly", lambda: stay(1000), leave, request_limit)
          vm.succeed("systemctl restart apps-caddy")
          client.wait_until_succeeds("nc -z ${worker}", timeout=180)
          back("loud")

      def limiter(app):
          """The process that passes on an app's output."""
          return vm.succeed(f"for p in $(pgrep -f '[l]imit-output'); do [ $(readlink /proc/$p/fd/4) != /run/apps-output/{app} ] || echo $p; done").strip()

      def cost():
          """Of Docker and all that it starts: CPU seconds, and MB written."""
          group = "/sys/fs/cgroup/system.slice/docker.service"
          cpu = int(vm.succeed(f"awk '/^usage_usec/ {{print $2}}' {group}/cpu.stat")) / 1e6
          io = vm.succeed(f"sync; cat {group}/io.stat").split()
          return cpu, sum(int(f.split("=")[1]) for f in io if f.startswith("wbytes=")) / 1e6

      def cpu_of(pid):
          return sum(int(n) for n in vm.succeed(f"cat /proc/{pid}/stat").rsplit(")", 1)[1].split()[11:13]) / 100

      def cost_of(flood, seconds=8, pid=None):
          """With pid, also what that one of them takes by itself."""
          own = cpu_of(pid) if pid else 0
          before, begin = cost(), time.monotonic()
          flood(seconds)
          time.sleep(1)
          quiet = probe()
          after, took = cost(), time.monotonic() - begin
          found = {"cores": round((after[0] - before[0]) / took, 3), "MB/s": round((after[1] - before[1]) / took, 2), "quiet": quiet}
          return found | ({"limiter": round((cpu_of(pid) - own) / took, 3)} if pid else {})

      def clock(name):
          vm.succeed(f"echo {name} > /sys/devices/system/clocksource/clocksource0/current_clocksource")

      # On a machine with cores to spare the quiet app may not notice, so the
      # control looks at what the same lines cost Docker. The test driver gives the
      # VM a slow clock, which Docker reads for each line, so all is measured with
      # the clock that the kernel prefers too.
      with case("an app that prints without end costs Docker little, and the quiet app nothing"):
          clean()
          events("loud")
          options = {
              "json-file": "",
              "json-file, non-blocking": "--log-opt mode=non-blocking",
              "local": "--log-driver local",
              "local, non-blocking": "--log-driver local --log-opt mode=non-blocking",
              "none": "--log-driver none",
          }
          slow = vm.succeed("cat /sys/devices/system/clocksource/clocksource0/current_clocksource").strip()
          best = vm.succeed("cat /sys/devices/system/clocksource/clocksource0/available_clocksource").split()[0]
          for name in dict.fromkeys([slow, best]):
              with case(f"the cost of output with {name}"):
                  clock(name)
                  alone = probe()
                  print(f"RESULT output, {name}, nothing printed: {cost_of(lambda n: None)}")
                  held = cost_of(lambda n: ask("loud", f"/flood?size=80&n={n}"), pid=limiter("loud"))
                  print(f"RESULT output, {name}, limited: {held}, quiet alone {alone}")
                  free = {}
                  for option, words in options.items():
                      if name != best and option != "json-file":
                          continue
                      with case(f"output through {option} with {name}"):
                          vm.succeed("docker rm -f free", timeout=120)
                          vm.succeed(f"docker run -d --name free --network app-loud --memory 512m --cpus 1 --annotation apps.output.whole=true {words} apps/loud:1", timeout=180)
                          ip = vm.succeed("docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' free").strip()
                          vm.wait_until_succeeds(f"curl -sf -m 5 http://{ip}:8080/", timeout=120)
                          free[option] = cost_of(lambda n: vm.succeed(f"curl -sS -m 20 'http://{ip}:8080/flood?size=80&n={n}'"))
                          print(f"RESULT output, {name}, {option}: {free[option]}")
                          vm.succeed("docker rm -f free", timeout=120)
                  assert held["quiet"]["failed"] == 0 and held["quiet"]["p95"] <= 3 * alone["p95"], (alone, held)
                  assert free["json-file"]["cores"] >= 3 * held["cores"], (held, free)
          clock(slow)
          left = [e["value"] for e in events("loud") if e["kind"] == "output"]
          assert sum(left) > 1000, left
          assert events("quiet") == []

      def hears(text):
          ask("loud", f"/print?text={text}")
          client.wait_until_succeeds(f"{curl()}/apps/loud/output | grep -c {text}", timeout=60)

      with case("what passes on the output has no rights, and little memory"):
          clean()
          pid = limiter("loud")
          status = vm.succeed(f"cat /proc/{pid}/status")
          print(status, vm.succeed(f"cat /proc/{pid}/cgroup"))
          fields = {k: v.split() for k, _, v in (line.partition(":") for line in status.splitlines())}
          user = fields["Uid"][0]
          assert set(fields["Uid"]) == set(fields["Gid"]) == {user} and int(user) >= 0x70000000, fields
          assert fields["Groups"] == [] and fields["NoNewPrivs"] == ["1"] and fields["NSpid"] == [pid, "1"], fields
          assert vm.succeed("stat -c %a /run/apps-output").strip() == "700"
          # It has no files but those that are open, and can't make any.
          assert vm.succeed(f"ls -A /proc/{pid}/root") == "" != vm.succeed("ls -A /proc/1/root")
          assert " ro," in vm.succeed(f"cat /proc/{pid}/mounts")
          # Each has a user of its own, which reaches only itself.
          other = limiter("quiet")
          act = f"setpriv --reuid={user} --regid={user} --clear-groups"
          vm.succeed(f"{act} sh -c 'kill -0 {pid}'")
          vm.fail(f"{act} sh -c 'kill -0 {other}'")
          daemon = "sh -c 'HOME=$(mktemp -d) nix --extra-experimental-features nix-command store info --store daemon'"
          vm.succeed(f"runuser -u tuhis -- {daemon}")
          vm.fail(f"runuser -u nobody -- {daemon}")
          assert int(fields["CapEff"][0], 16) == int(fields["CapPrm"][0], 16) == 0, fields
          assert int(fields["VmRSS"][0]) < 20000, fields
          assert vm.succeed(f"readlink /proc/{pid}/ns/net") != vm.succeed("readlink /proc/1/ns/net")
          assert vm.succeed(f"cat /proc/{pid}/cgroup").strip().endswith("/system.slice/docker.service")

      with case("output goes on when Docker and the worker restart"):
          clean()
          pid = limiter("loud")
          hears("first")
          same = vm.succeed("docker inspect -f '{{.Id}} {{.State.StartedAt}}' app-loud")
          vm.succeed("systemctl restart docker", timeout=300)
          vm.wait_for_unit("apps-worker.service", timeout=300)
          client.wait_until_succeeds("nc -z ${worker}", timeout=180)
          assert same == vm.succeed("docker inspect -f '{{.Id}} {{.State.StartedAt}}' app-loud")
          assert limiter("loud") == pid
          hears("second")
          log = api("GET", "/apps/loud/logs")["log"]
          assert "first" in log and "second" in log, log

      with case("Docker's other commands work as before"):
          clean()
          pid = limiter("loud")
          vm.succeed("docker update --cpus 2 app-loud", "docker pause app-loud", "docker unpause app-loud", timeout=120)
          hears("third")
          vm.succeed("docker restart app-loud", timeout=180)
          back("loud")
          assert limiter("loud") not in ("", pid)
          hears("fourth")
          api("POST", "/apps/loud/stop")
          assert limiter("loud") == ""
          api("POST", "/apps/loud/start")
          back("loud")

      # The app finds out when it prints next. This one, like most, ends then.
      with case("an app whose output has nowhere to go starts again"):
          clean()
          old = limiter("loud")
          vm.succeed(f"kill -9 {old}")
          client.execute("curl -s -m 20 -H 'Host: loud.apps.tuhis.fi' 'http://${visited}/print?text=lost'")
          vm.wait_until_succeeds("test $(docker inspect -f '{{.RestartCount}}' app-loud) -gt 0", timeout=120)
          back("loud")
          assert limiter("loud") not in ("", old)
          hears("fifth")

      no_failures()
    '';
}
