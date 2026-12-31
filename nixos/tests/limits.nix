# A quiet app beside a loud one, both deployed through the worker. Each limit has
# a case: the loud app runs into it, the worker's report names that limit and no
# other, and the quiet app doesn't notice (docs/07-resource-limits.md).
{ pkgs, lib, ... }:
let
  inherit (import ./common.nix { inherit pkgs lib; }) prelude vm client;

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
  name = "limits";
  nodes = {
    inherit vm;
    client = {
      imports = [ client ];
      environment.systemPackages = [ load ];
    };
  };

  testScript =
    { nodes, ... }:
    ''
      ${prelude nodes}
      def usage():
          """What the worker knows once it has looked again."""
          before = api("GET", "/usage")["at"]
          for _ in range(40):
              u = api("GET", "/usage")
              if u["at"] > before:
                  return u
              time.sleep(1)
          raise Exception("the worker doesn't look")

      def of(u, app):
          return next(a for a in u["apps"] if a["name"] == app)

      def kinds(app):
          # Docker may tell of the end one look after the kernel.
          usage()
          return [e["kind"] for e in of(usage(), app)["events"]]

      def order(app, path):
          """The app may die of it."""
          client.execute(f"curl -s -m 20 -H 'Host: {app}.apps.tuhis.fi' 'http://${nodes.vm.networking.primaryIPAddress}:8080{path}'")

      def back(app):
          client.wait_until_succeeds(f"curl -sf -m 5 -H 'Host: {app}.apps.tuhis.fi' http://${nodes.vm.networking.primaryIPAddress}:8080/ | grep ok", timeout=90)

      def container(app):
          return vm.succeed(f"docker inspect -f '{{{{.Id}}}}' app-{app}").strip()

      def limits(app, expect=200, **asked):
          return api("PUT", f"/apps/{app}/limits", shlex.quote(json.dumps(asked)), expect)

      def cgroup(app, file):
          return vm.succeed(f"cat /sys/fs/cgroup/apps.slice/*.slice/apps-*-a{app}.slice/{file}").strip()

      with case("an app moves to its owner's group once the owner is known"):
          deploy("quiet", 1, "${app}")
          deploy("loud", 1, "${app}", "?owner=8")
          get("quiet", "/keep?text=precious")
          vm.succeed("test -d /sys/fs/cgroup/apps.slice/apps-x1001.slice/apps-x1001-a1001.slice")
          limits("quiet", owner=7)
          assert "precious" in get("quiet", "/note")
          vm.succeed("test -d /sys/fs/cgroup/apps.slice/apps-u7.slice/apps-u7-a1001.slice/docker-*.scope")
          vm.succeed("test ! -e /sys/fs/cgroup/apps.slice/apps-x1001.slice/apps-x1001-a1001.slice")
          vm.succeed("test -d /sys/fs/cgroup/apps.slice/apps-u8.slice/apps-u8-a1002.slice/docker-*.scope")
          same = container("quiet")
          limits("quiet", owner=7)
          assert container("quiet") == same
          assert [o["owner"] for o in usage()["owners"]] == [7, 8]

      with case("limits change while the app runs"):
          same = container("loud")
          limits("loud", owner=8, limits={"memory_mb": 128, "milli_cpu": 500, "data_mb": 20})
          assert container("loud") == same
          assert cgroup(1002, "memory.high") == str(128 * 2**20)
          # Somewhat higher, for what waits for the disk.
          assert cgroup(1002, "memory.max") == cgroup(1002, "docker-*.scope/memory.max") == str(160 * 2**20)
          assert cgroup(1002, "cpu.max") == cgroup(1002, "docker-*.scope/cpu.max") == "50000 100000"
          assert "no space left" in get("loud", "/fill?n=40")
          limits("loud", expect=400, owner=8, limits={"memory_mb": 999999})
          order("loud", "/hold?n=60")
          assert "MB of memory now" in limits("loud", expect=409, owner=8, limits={"memory_mb": 64})["error"]
          assert of(usage(), "loud")["limits"]["memory_mb"] == 128

      # An app of its own for each: it has no other event then.
      with case("the report names the limit that was hit, and no other"):
          assert kinds("quiet") == [], of(usage(), "quiet")
          for i, (name, path, want) in enumerate([
              ("memory", "/hold?n=400", "memory"),
              ("threads", "/fork?n=400", "pids"),
              ("data", "/fill?n=40", "data"),
              ("mistake", "/exit?n=3", "exited"),
              ("liar", "/print?text=Ran+out+of+memory+(512+MB)+oom-kill", None),
          ]):
              deploy(name, 1, "${app}", f"?owner={20 + i}&memory_mb=256&data_mb=20")
              usage()
              order(name, path)
              time.sleep(2)
              back(name)
              found = kinds(name)
              print(name, found, of(usage(), name))
              assert set(found) == ({want} if want else set()), (name, found)
          assert kinds("quiet") == []

      with case("events outlive the worker, and are told once"):
          before = {a["name"]: a["events"] for a in usage()["apps"]}
          vm.succeed("systemctl restart apps-worker")
          client.wait_until_succeeds("nc -z ${nodes.vm.networking.primaryIPAddress} 8444", timeout=60)
          client.wait_until_succeeds(f"{curl()}/usage | grep '\"at\"'", timeout=60)
          assert {a["name"]: a["events"] for a in usage()["apps"]} == before

      with case("ten series for each app, whatever it does"):
          metrics = client.succeed("curl -s http://${nodes.vm.networking.primaryIPAddress}:9101/metrics")
          assert metrics.count('app="loud"') == metrics.count('app="memory"') == 10, metrics

      def probe(app, path="/cpu", seconds=8):
          out = client.succeed(f"load probe http://${nodes.vm.networking.primaryIPAddress}:8080{path} {app}.apps.tuhis.fi {seconds}")
          print(app, path, out)
          return json.loads(out)

      def compare(what, load, unlimit, limit, path="/cpu"):
          """The quiet app alone, beside the load, and beside it without the limit."""
          # The runner's own speed changes, so each pair is measured close together,
          # and the middle one of three counts.
          pairs = []
          for _ in range(3):
              alone = probe("quiet", path)
              load()
              time.sleep(2)
              beside = probe("quiet", path)
              assert beside["failed"] == 0, beside
              pairs.append((alone, beside))
              time.sleep(4)  # until the load ends
          pairs.sort(key=lambda pair: pair[1]["p95"] / pair[0]["p95"])
          print(f"RESULT {what}, times slower: {[round(b['p95'] / a['p95'], 2) for a, b in pairs]}")
          alone, beside = pairs[1]
          unlimit()
          load()
          time.sleep(2)
          control = probe("quiet", path)
          limit()
          print(f"RESULT {what}: alone {alone}, beside it {beside}, without the limit {control}")
          assert beside["p95"] <= 3 * alone["p95"], pairs
          assert control["failed"] > 0 or control["p95"] >= 1.5 * beside["p95"], (beside, control)

      def running():
          return vm.succeed("systemctl show -p Id -p NRestarts -p ActiveEnterTimestamp docker sshd apps-caddy apps-worker")

      crew = [f"crew{i}" for i in range(5)]
      with case("one person's apps share their memory, and only one of theirs is ended"):
          for i, name in enumerate(crew):
              deploy(name, 1, "${app}", "?owner=40&owner_memory_mb=512")
          usage()
          for name in crew[:3]:
              order(name, "/hold?n=60")  # within what they are promised
          same = [container(a) for a in crew[:3]] + [container("quiet")]
          before = {a["name"]: a["events"] for a in usage()["apps"]}
          # From below its promise to its limit, as fast as it can.
          order("crew4", "/hold?n=400")
          time.sleep(3)
          back("crew4")
          assert set(kinds("crew4")) == {"owner_memory"}, of(usage(), "crew4")
          after = {a["name"]: a["events"] for a in usage()["apps"]}
          assert {k: v for k, v in after.items() if k != "crew4"} == {k: v for k, v in before.items() if k != "crew4"}, after
          assert same == [container(a) for a in crew[:3]] + [container("quiet")]
          vm.succeed("journalctl -u apps-worker | grep 'ending an app' | grep crew4")
          # The control: with more for the group nobody is ended. Set by the worker,
          # which puts back within a minute what somebody else changes.
          limits("crew4", owner=40, owner_limits={"memory_mb": 2048})
          vm.wait_until_succeeds(f"grep -x {2048 * 2**20} /sys/fs/cgroup/apps.slice/apps-u40.slice/memory.high", timeout=90)
          count = len(of(usage(), "crew4")["events"])
          order("crew4", "/hold?n=400")
          assert get("crew4") == "ok\n" and len(of(usage(), "crew4")["events"]) == count
          vm.succeed("docker restart app-crew4")
          back("crew4")
          limits("crew4", owner=40, owner_limits={"memory_mb": 512})
          vm.wait_until_succeeds(f"grep -x {512 * 2**20} /sys/fs/cgroup/apps.slice/apps-u40.slice/memory.high", timeout=90)

      with case("one app too many is refused, and those that are there stay"):
          room = int(vm.succeed("cat /sys/fs/cgroup/apps.slice/memory.high")) // (128 * 2**20)
          there = [a["name"] for a in api("GET", "/apps")["apps"]]
          for i in range(len(there), room):
              deploy(f"filler{i}", 1, "${app}", f"?owner={90 + i}")
          assert "server is full" in api("PUT", "/apps/toomany/deployments/1?owner=89", "@${app}", expect=507)["error"]
          assert "ok" in get("quiet")
          # The VM of this test is small, so make room for the next cases.
          for name in ["threads", "data", "liar"] + [f"filler{i}" for i in range(len(there), room)]:
              api("DELETE", f"/apps/{name}")

      with case("all apps together stop neither the system nor a build"):
          before = running()
          hogs = [f"hog{i}" for i in range(3)]
          for i, name in enumerate(hogs):
              deploy(name, 1, "${app}", f"?owner={50 + i}")
          quiet = container("quiet")
          usage()
          api("PUT", "/apps/hog0/deployments/2?owner=50", "@${app}", expect=202)
          for name in hogs[1:]:
              order(name, "/hold?n=440")
          order("loud", "/exit?n=0")
          back("loud")
          limits("loud", owner=8, limits={"memory_mb": 1024})
          order("loud", "/hold?n=900")
          time.sleep(3)
          assert wait("hog0", 2)["state"] == "live"
          found = {a: kinds(a) for a in hogs + ["loud", "quiet"] + crew[:3]}
          print(found)
          ended = [a for a, k in found.items() if "server_memory" in k]
          assert ended and set(ended) <= set(hogs + ["loud"]), found
          assert container("quiet") == quiet and found["quiet"] == []
          assert running() == before
          for name in hogs + ["loud"]:
              api("DELETE" if name in hogs else "POST", f"/apps/{name}" + ("" if name in hogs else "/stop"))

      with case("a person with five busy apps gets no more CPU than a person with one"):
          def busy(app):
              return int(vm.succeed(f"awk '/usage_usec/ {{print $2}}' /sys/fs/cgroup/apps.slice/apps-u{app}.slice/cpu.stat"))
          limits("memory", owner=20, limits={"milli_cpu": 4000})
          # An app sees as many CPUs as it had when it started, and two at least.
          vm.succeed("docker restart app-memory")
          back("memory")
          order("memory", "/burn?n=4&s=20")
          for name in crew:
              order(name, "/burn?n=4&s=20")
          time.sleep(2)
          begin = [busy(20), busy(40)]
          time.sleep(8)
          one, five = [b - a for a, b in zip(begin, [busy(20), busy(40)])]
          print(f"RESULT CPU of one app {one}, of five {five}")
          assert 0.6 < one / five < 1.7, (one, five)
          time.sleep(12)
          assert of(usage(), "crew0")["held_back"] > 0

      with case("the quiet app doesn't notice them"):
          def unlimit():
              # Or it would put the limits back during the control.
              vm.succeed("systemctl kill -s STOP apps-worker")
              vm.succeed("systemctl set-property --runtime apps-u40.slice CPUWeight=10000")
              for d in vm.succeed("ls -d /sys/fs/cgroup/apps.slice/apps-u40.slice/apps-*").split():
                  vm.succeed(f"systemctl set-property --runtime {d.split('/')[-1]} CPUQuota=")
              for name in crew:
                  vm.succeed(f"docker update --cpus 4 app-{name}")
          def limit():
              vm.succeed("systemctl kill -s CONT apps-worker")
              limits("crew0", owner=40, owner_limits={"memory_mb": 512})
              vm.succeed("systemctl set-property --runtime apps-u40.slice CPUWeight=100")
          compare("CPU", lambda: [order(a, "/burn?n=4&s=13") for a in crew], unlimit, limit)

      with case("disk speed"):
          deploy("disk", 1, "${app}", "?owner=70")
          slice = vm.succeed("ls -d /sys/fs/cgroup/apps.slice/apps-u70.slice/apps-*").split("/")[-1].strip()
          assert len(vm.succeed(f"cat /sys/fs/cgroup/apps.slice/apps-u70.slice/{slice}/io.max").splitlines()) == 2
          # Three times its memory, faster than its disk speed: what waits for the
          # disk must slow an app down, not end it.
          deploy("writer", 1, "${app}", "?owner=71&memory_mb=128")
          same = container("writer"), container("disk")
          order("writer", "/fill?n=400")
          order("disk", "/fill?n=900")
          # Only what is in the file counts, also while it grows.
          project = slice.removesuffix(".slice").split("-a")[-1]
          counted = vm.succeed(
              "while [ $(stat -c %s /appdata/apps/disk/data/fill || echo 0) -lt $((900 << 20)) ]; do "
              f"xfs_quota -x -c 'report -p -n -N -b' /appdata | awk '$1 == \"#{project}\" {{ print $2 }}'; sleep 0.2; done | sort -n | tail -1",
              timeout=300,
          )
          print(f"RESULT a file of 900 MB counted as at most {int(counted) / 1024} MB while it grew")
          assert 800 << 10 < int(counted) < 905 << 10, counted
          for name, size in [("writer", 400), ("disk", 900)]:
              vm.wait_until_succeeds(f"test $(stat -c %s /appdata/apps/{name}/data/fill) = {size * 2**20}", timeout=300)
              assert kinds(name) == [], of(usage(), name)
          assert (container("writer"), container("disk")) == same
          assert vm.succeed("docker inspect -f '{{.RestartCount}}' app-writer app-disk").split() == ["0", "0"]
          api("DELETE", "/apps/writer")
          vm.succeed("sync")
          real = vm.succeed("basename $(readlink -f /dev/disk/by-id/virtio-appdata)").strip()
          number = vm.succeed(f"cat /sys/block/{real}/dev").strip()

          def done():
              line = vm.succeed(f"grep '^{number} ' /sys/fs/cgroup/apps.slice/apps-u70.slice/{slice}/io.stat || echo {number}")
              return {k: int(v) for k, v in (f.split("=") for f in line.split()[1:])}

          def rate(path, key):
              """What the loud app gets a second, with the quiet one beside it."""
              order("disk", f"{path}?n=16")
              time.sleep(4)
              begin, t = done().get(key, 0), time.monotonic()
              quiet = probe("quiet", "/sync", 8)
              n = (done().get(key, 0) - begin) / (time.monotonic() - t)
              time.sleep(6)
              return n, quiet

          alone = probe("quiet", "/sync")
          for path, key, most in [("/write", "wbytes", 10 * 2**20), ("/syncs", "wios", 200), ("/read", "rbytes", 20 * 2**20)]:
              if path == "/read":
                  # Less memory than the file has, so that it is read from the disk.
                  limits("disk", owner=70, limits={"memory_mb": 128})
              held, quiet = rate(path, key)
              if path == "/write":  # before the worker restarts and forgets the hour
                  assert of(usage(), "disk")["io_wait"] > 0, of(usage(), "disk")
              vm.succeed(*[f"systemctl set-property --runtime {slice} 'IO{w}=/appdata infinity'" for w in ["ReadBandwidthMax", "WriteBandwidthMax", "ReadIOPSMax", "WriteIOPSMax"]])
              free, control = rate(path, key)
              vm.succeed("systemctl restart apps-worker")
              client.wait_until_succeeds("nc -z ${nodes.vm.networking.primaryIPAddress} 8444", timeout=60)
              vm.wait_until_succeeds(f"grep -E '^{number} rbps=[0-9]' /sys/fs/cgroup/apps.slice/apps-u70.slice/{slice}/io.max", timeout=60)
              print(f"RESULT disk {path}: held to {held:.0f} of {most}, {free:.0f} without; quiet alone {alone}, beside it {quiet}, without the limit {control}")
              assert most / 4 < held < most * 1.2 and free > held * 1.5, (path, held, free)
              assert quiet["failed"] == 0 and quiet["p95"] <= 3 * alone["p95"], (path, alone, quiet)

      with case("one person's disk space is theirs alone"):
          deploy("hoard", 1, "${app}", "?owner=80&owner_disk_mb=100")
          order("hoard", "/fill?n=60")
          deploy("hoard", 2, "${app}", "?owner=80&owner_disk_mb=2000")  # this makes a copy
          u = of(usage(), "hoard")
          assert u["disk"] >= 2 * u["data"] >= 120 * 2**20, u
          no = api("PUT", "/apps/hoard/deployments/3?owner=80&owner_disk_mb=100", "@${app}", expect=507)
          assert "hoard 0." in no["error"], no
          assert "ok" in get("hoard")
          # Starting again under another name frees nothing until the trash is emptied.
          api("DELETE", "/apps/hoard")
          assert "deleted apps" in api("PUT", "/apps/again/deployments/1?owner=80&owner_disk_mb=50", "@${app}", expect=507)["error"]
          deploy("other", 1, "${app}", "?owner=81")
          api("DELETE", "/apps/other")

      with case("an app that keeps dying is stopped, and its visitors are told"):
          order("mistake", "/doom")
          for _ in range(300):
              if of(api("GET", "/usage"), "mistake")["crashed"]:
                  break
              time.sleep(1)
          assert kinds("mistake")[-1] == "crashes"
          assert "kept crashing" in get("mistake")
          assert "dying, as told" in api("GET", "/apps/mistake/logs")["log"]
          vm.fail("docker container inspect app-mistake")

      with case("limits last through a reboot"):
          vm.succeed("sync")
          vm.shutdown()
          vm.start()
          back("quiet")
          client.wait_until_succeeds("nc -z ${nodes.vm.networking.primaryIPAddress} 8444", timeout=120)
          vm.wait_until_succeeds("grep -x '400000 100000' /sys/fs/cgroup/apps.slice/apps-u20.slice/apps-u20-a*.slice/cpu.max", timeout=60)
          vm.wait_until_succeeds(f"grep -x {512 * 2**20} /sys/fs/cgroup/apps.slice/apps-u40.slice/memory.high", timeout=60)
          assert vm.succeed("cat /sys/fs/cgroup/apps.slice/memory.max").strip() != "max"
          assert "precious" in get("quiet", "/note")
          assert "kept crashing" in get("mistake")
          vm.succeed("rm /appdata/apps/mistake/data/die")
          api("POST", "/apps/mistake/start")
          assert get("mistake") == "ok\n" and not of(usage(), "mistake")["crashed"]

      no_failures()
    '';
}
