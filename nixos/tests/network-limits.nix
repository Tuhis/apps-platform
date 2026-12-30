# What one app may take of the network and of visitors' requests
# (docs/07-resource-limits.md, D8 and D9). As in limits.nix, a quiet app is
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
    inherit vm;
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

      def background(command):
          client.succeed(f"systemd-run --collect -p LimitNOFILE=65536 -p StandardOutput=truncate:/tmp/load --unit=load-$(date +%s%N) {command}")

      def quieten():
          client.succeed("systemctl stop 'load-*'")

      def transfer(what):
          path = f"/transfer?to=${internet}:80&n=16&seconds=100&what={what}"
          background(f"$(command -v curl) -sS -m 110 -o /dev/null -H 'Host: loud.apps.tuhis.fi' {shlex.quote('http://${visited}' + path)}")
          time.sleep(4)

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
          assert connect() == 512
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
              print(f"RESULT connecting, {step}: {n} open, {more} refused")
              if limited:
                  assert n == 512 and more > 0, (step, n, more)
              else:
                  assert n > 1000, n
          print(f"RESULT connecting: {json.dumps(took)}")
          for step in ["beside", "back"]:
              assert took[step]["failed"] == 0 and took[step]["p95"] <= 3 * took["alone"]["p95"], (step, took)

      def stay(n, kind="plain"):
          background(f"$(command -v load) stay ${visited} loud.apps.tuhis.fi {n} {kind}")
          client.wait_until_succeeds("test -s /tmp/load", timeout=120)
          return json.loads(client.succeed("cat /tmp/load"))

      with case("an app has 200 requests at a time, of any kind"):
          clean()
          events("loud")
          for kind, status in [("plain", "200"), ("websocket", "101")]:
              got = stay(260, kind)
              assert got == {status: 200, "503": 60}, got
              assert "busy" in ask("loud", "/")
              assert "ok" in ask("quiet", "/")
              leave()
          turned = sum(e["value"] for e in events("loud") if e["kind"] == "requests")
          assert turned >= 122, turned
          assert events("quiet") == []

      with case("an app's headers have a limit, and Caddy goes on"):
          clean()
          pid = vm.succeed("systemctl show -P MainPID apps-caddy")
          assert ask("loud", "/headers?n=16384").strip() == "ok"
          many = "seq 60 | xargs -P 60 -I{} curl -s -m 30 -o /dev/null -w '%{http_code}\\n' -H 'Host: loud.apps.tuhis.fi' http://${visited}/headers"
          got = client.succeed(many + " || true", timeout=120).split()
          print(f"RESULT endless headers: {set(got)}, Caddy's peak is {vm.succeed('systemctl show -P MemoryPeak apps-caddy').strip()}")
          assert got == ["503"] * 60, got
          assert "ok" in ask("quiet", "/")
          assert ask("loud", "/headers?n=16384").strip() == "ok"
          assert vm.succeed("systemctl show -P MainPID apps-caddy") == pid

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

      no_failures()
    '';
}
