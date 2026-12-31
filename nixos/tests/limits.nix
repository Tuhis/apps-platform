# A quiet app beside a loud one, both deployed through the worker. Each limit has
# a case: the loud app runs into it, the worker's report names that limit and no
# other, and the quiet app doesn't notice (docs/07-resource-limits.md).
#
# These are several tests: common.nix says why.
{ pkgs, lib }:
let
  inherit (import ./common.nix { inherit pkgs lib; })
    prelude
    vm
    client
    load
    loadApp
    ;

  test =
    {
      settings ? { },
      script,
    }:
    {
      nodes = {
        vm.imports = [
          vm
          settings
        ];
        client = {
          imports = [ client ];
          environment.systemPackages = [ load ];
        };
      };
      testScript =
        { nodes, ... }:
        ''
          ${prelude nodes}
          ${words nodes.vm.networking.primaryIPAddress}
          ${script nodes.vm.networking.primaryIPAddress}
          no_failures()
        '';
    };

  words = address: ''
    app_source = "${loadApp}"

    def usage():
        """What the worker knows once it has looked again."""
        before = api("GET", "/usage")["at"]
        for _ in range(200):
            u = api("GET", "/usage")
            if u["at"] > before:
                return u
            time.sleep(0.2)
        raise Exception("the worker doesn't look")

    def of(u, app):
        return next(a for a in u["apps"] if a["name"] == app)

    def events():
        """The kinds of each app's events."""
        # Docker may tell of the end one look after the kernel.
        usage()
        return {a["name"]: [e["kind"] for e in a["events"]] for a in usage()["apps"]}

    def order(app, path):
        """The app may die of it."""
        client.execute(f"curl -s -m 20 -H 'Host: {app}.apps.tuhis.fi' 'http://${address}:8080{path}'")

    def back(app):
        client.wait_until_succeeds(f"curl -sf -m 5 -H 'Host: {app}.apps.tuhis.fi' http://${address}:8080/ | grep ok", timeout=90)

    def container(app):
        return vm.succeed(f"docker inspect -f '{{{{.Id}}}}' app-{app}").strip()

    def limits(app, expect=200, **asked):
        return api("PUT", f"/apps/{app}/limits", shlex.quote(json.dumps(asked)), expect)

    def cgroup(app, file):
        return vm.succeed(f"cat /sys/fs/cgroup/apps.slice/*.slice/apps-*-a{app}.slice/{file}").strip()

    def deploy_new(*apps):
        """Each is a name and what is asked for it."""
        deploy_all(*[(name, 1, app_source, query) for name, query in apps])

    def probe(app, path="/cpu", seconds=5):
        out = client.succeed(f"load probe http://${address}:8080{path} {app}.apps.tuhis.fi {seconds}")
        print(app, path, out)
        return json.loads(out)
  '';

  # For the tests of the disk's speed: the app disk has its own person, 70.
  disk = address: ''
    real = vm.succeed("basename $(readlink -f /dev/disk/by-id/virtio-appdata)").strip()
    number = vm.succeed(f"cat /sys/block/{real}/dev").strip()

    def slice_of(owner):
        return vm.succeed(f"ls -d /sys/fs/cgroup/apps.slice/apps-u{owner}.slice/apps-*").split("/")[-1].strip()

    def done(key):
        line = vm.succeed(f"grep '^{number} ' /sys/fs/cgroup/apps.slice/apps-u70.slice/{slice_of(70)}/io.stat || echo {number}")
        return int(dict(f.split("=") for f in line.split()[1:]).get(key, 0))

    def rate(path, key):
        """What the loud app gets a second, with the quiet one beside it."""
        order("disk", f"{path}?n=60")
        time.sleep(3)
        begin, t = done(key), time.monotonic()
        quiet = probe("quiet", "/sync", 6)
        n = (done(key) - begin) / (time.monotonic() - t)
        order("disk", "/calm")
        return n, quiet

    def disk_speed(path, key, most, alone):
        held, quiet = rate(path, key)
        if path == "/write":  # before the worker restarts and forgets the hour
            assert of(usage(), "disk")["io_wait"] > 0, of(usage(), "disk")
        slice = slice_of(70)
        vm.succeed(*[f"systemctl set-property --runtime {slice} 'IO{w}=/appdata infinity'" for w in ["ReadBandwidthMax", "WriteBandwidthMax", "ReadIOPSMax", "WriteIOPSMax"]])
        free, control = rate(path, key)
        vm.succeed("systemctl restart apps-worker")
        client.wait_until_succeeds("nc -z ${address} 8444", timeout=60)
        vm.wait_until_succeeds(f"grep -E '^{number} rbps=[0-9]' /sys/fs/cgroup/apps.slice/apps-u70.slice/{slice}/io.max", timeout=60)
        print(f"RESULT disk {path}: held to {held:.0f} of {most}, {free:.0f} without; quiet alone {alone}, beside it {quiet}, without the limit {control}")
        assert most / 4 < held < most * 1.2 and free > held * 1.5, (path, held, free)
        assert quiet["failed"] == 0 and quiet["p95"] <= 3 * alone["p95"], (path, alone, quiet)
  '';
in
{
  limits-reports = test {
    script = address: ''
      with case("an app moves to its owner's group once the owner is known"):
          deploy_new(("quiet", ""), ("loud", "?owner=8"))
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
          tries = [
              ("memory", "/hold?n=400", "memory"),
              ("threads", "/fork?n=400", "pids"),
              ("data", "/fill?n=40", "data"),
              ("mistake", "/exit?n=3", "exited"),
              ("liar", "/print?text=Ran+out+of+memory+(512+MB)+oom-kill", None),
          ]
          deploy_new(*[(name, f"?owner={20 + i}&memory_mb=256&data_mb=20") for i, (name, _, _) in enumerate(tries)])
          found = events()
          assert found["quiet"] == [], found
          for name, path, _ in tries:
              order(name, path)
          time.sleep(2)
          for name, _, _ in tries:
              back(name)
          found = events()
          print(found)
          for name, _, want in tries:
              assert set(found[name]) == ({want} if want else set()), (name, found)
          assert found["quiet"] == [], found

      with case("events outlive the worker, and are told once"):
          before = {a["name"]: a["events"] for a in usage()["apps"]}
          vm.succeed("systemctl restart apps-worker")
          client.wait_until_succeeds("nc -z ${address} 8444", timeout=60)
          client.wait_until_succeeds(f"{curl()}/usage | grep '\"at\"'", timeout=60)
          assert {a["name"]: a["events"] for a in usage()["apps"]} == before

      with case("sixteen series for each app that was live, whatever it does"):
          metrics = client.succeed("curl -s http://${address}:9101/metrics")
          assert metrics.count('app="loud"') == metrics.count('app="memory"') == 16, metrics
    '';
  };

  limits-memory = test {
    # Less than in the others, so that fewer apps fill it.
    settings.virtualisation.memorySize = lib.mkForce 3584;
    script = address: ''
      crew = [f"crew{i}" for i in range(5)]
      deploy_new(("quiet", "?owner=7"), *[(name, "?owner=40&owner_memory_mb=512") for name in crew])

      with case("one person's apps share their memory, and only one of theirs is ended"):
          usage()
          for name in crew[:3]:
              order(name, "/hold?n=60")  # within what they are promised
          same = [container(a) for a in crew[:3] + ["quiet"]]
          before = {a["name"]: a["events"] for a in usage()["apps"]}
          # From below its promise to its limit, as fast as it can.
          order("crew4", "/hold?n=400")
          time.sleep(3)
          back("crew4")
          assert set(events()["crew4"]) == {"owner_memory"}, of(usage(), "crew4")
          after = {a["name"]: a["events"] for a in usage()["apps"]}
          assert {k: v for k, v in after.items() if k != "crew4"} == {k: v for k, v in before.items() if k != "crew4"}, after
          assert same == [container(a) for a in crew[:3] + ["quiet"]]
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
          print(f"RESULT there is room for {room} apps")
          assert len(there) < room
          deploy_new(*[(f"filler{i}", f"?owner={90 + i}") for i in range(len(there), room)])
          assert "server is full" in api("PUT", "/apps/toomany/deployments/1?owner=89", f"@{app_source}", expect=507)["error"]
          assert "ok" in get("quiet")
    '';
  };

  limits-server = test {
    script = address: ''
      def running():
          return vm.succeed("systemctl show -p Id -p NRestarts -p ActiveEnterTimestamp docker sshd apps-caddy apps-worker")

      with case("all apps together stop neither the system nor a build"):
          crew = [f"crew{i}" for i in range(3)]
          hogs = [f"hog{i}" for i in range(3)]
          deploy_new(
              ("quiet", "?owner=7"),
              ("loud", "?owner=8&memory_mb=1024"),
              *[(name, "?owner=40&owner_memory_mb=512") for name in crew],
              *[(name, f"?owner={50 + i}") for i, name in enumerate(hogs)],
          )
          for name in crew:
              order(name, "/hold?n=60")
          before = running()
          quiet = container("quiet")
          usage()
          api("PUT", "/apps/hog0/deployments/2?owner=50", f"@{app_source}", expect=202)
          for name in hogs[1:]:
              order(name, "/hold?n=440")
          order("loud", "/hold?n=900")
          time.sleep(3)
          assert wait("hog0", 2)["state"] == "live"
          found = events()
          print(found)
          ended = [a for a, k in found.items() if "server_memory" in k]
          assert ended and set(ended) <= set(hogs + ["loud"]), found
          assert container("quiet") == quiet and found["quiet"] == []
          assert running() == before
          for name in hogs + ["loud"]:
              api("DELETE", f"/apps/{name}")

      with case("one person's disk space is theirs alone"):
          deploy("hoard", 1, app_source, "?owner=80&owner_disk_mb=100")
          order("hoard", "/fill?n=60")
          deploy("hoard", 2, app_source, "?owner=80&owner_disk_mb=2000")  # this makes a copy
          u = of(usage(), "hoard")
          assert u["disk"] >= 2 * u["data"] >= 120 * 2**20, u
          no = api("PUT", "/apps/hoard/deployments/3?owner=80&owner_disk_mb=100", f"@{app_source}", expect=507)
          assert "hoard 0." in no["error"], no
          assert "ok" in get("hoard")
          # Starting again under another name frees nothing until the trash is emptied.
          api("DELETE", "/apps/hoard")
          assert "deleted apps" in api("PUT", "/apps/again/deployments/1?owner=80&owner_disk_mb=50", f"@{app_source}", expect=507)["error"]
          deploy("other", 1, app_source, "?owner=81")
    '';
  };

  limits-cpu = test {
    script = address: ''
      crew = [f"crew{i}" for i in range(5)]
      # An app sees as many CPUs as it had when it started, and two at least.
      deploy_new(("quiet", "?owner=7"), ("single", "?owner=20&milli_cpu=4000"), *[(name, "?owner=40") for name in crew])

      with case("a person with five busy apps gets no more CPU than a person with one"):
          def busy(owner):
              return int(vm.succeed(f"awk '/usage_usec/ {{print $2}}' /sys/fs/cgroup/apps.slice/apps-u{owner}.slice/cpu.stat"))
          for name in ["single"] + crew:
              order(name, "/burn?n=4&s=60")
          time.sleep(2)
          begin = [busy(20), busy(40)]
          time.sleep(8)
          one, five = [b - a for a, b in zip(begin, [busy(20), busy(40)])]
          print(f"RESULT CPU of one app {one}, of five {five}")
          assert 0.6 < one / five < 1.7, (one, five)
          for name in ["single"] + crew:
              order(name, "/calm")
          assert of(usage(), "crew0")["held_back"] > 0

      with case("the quiet app doesn't notice them"):
          def load(on):
              for name in crew:
                  order(name, "/burn?n=4&s=60" if on else "/calm")
              time.sleep(1)
          # The runner's own speed changes, so each pair is measured close together,
          # and the middle one of three counts.
          pairs = []
          for _ in range(3):
              alone = probe("quiet")
              load(True)
              beside = probe("quiet")
              load(False)
              assert beside["failed"] == 0, beside
              pairs.append((alone, beside))
          pairs.sort(key=lambda pair: pair[1]["p95"] / pair[0]["p95"])
          print(f"RESULT CPU, times slower: {[round(b['p95'] / a['p95'], 2) for a, b in pairs]}")
          alone, beside = pairs[1]
          # The control, without the limit. The worker rests, or it would put the
          # limits back.
          vm.succeed("systemctl kill -s STOP apps-worker")
          vm.succeed("systemctl set-property --runtime apps-u40.slice CPUWeight=10000")
          for d in vm.succeed("ls -d /sys/fs/cgroup/apps.slice/apps-u40.slice/apps-*").split():
              vm.succeed(f"systemctl set-property --runtime {d.split('/')[-1]} CPUQuota=")
          for name in crew:
              vm.succeed(f"docker update --cpus 4 app-{name}")
          load(True)
          control = probe("quiet")
          print(f"RESULT CPU: alone {alone}, beside it {beside}, without the limit {control}")
          assert beside["p95"] <= 3 * alone["p95"], pairs
          assert control["failed"] > 0 or control["p95"] >= 1.5 * beside["p95"], (beside, control)
    '';
  };

  limits-disk-space = test {
    script = address: ''
      ${disk address}
      # Three times its memory, faster than its disk speed: what waits for the disk
      # must slow an app down, not end it. How much larger the file is than the
      # memory matters, not its size, so the memory is as little as an app can have.
      with case("an app that writes more than its memory holds isn't ended"):
          deploy_new(("quiet", "?owner=7"), ("writer", "?owner=71&memory_mb=64"), ("disk", "?owner=70&memory_mb=64"))
          slice = slice_of(70)
          same = container("writer"), container("disk")
          # They answer when they are done, so ask from the VM, in the background.
          for name in ["writer", "disk"]:
              vm.succeed(f"systemd-run curl -s -m 300 -H 'Host: {name}.apps.tuhis.fi' 'http://127.0.0.1:8080/fill?n=200'")
          # Only what is in the file counts, also while it grows. What still waits in
          # memory isn't counted yet, so this looks until all of it is.
          project = slice.removesuffix(".slice").split("-a")[-1]
          counted = vm.succeed(
              "most=0; while [ $most -lt $((200 << 10)) ]; do "
              f"now=$(xfs_quota -x -c 'report -p -n -N -b' /appdata | awk '$1 == \"#{project}\" {{ n = $2 }} END {{ print n + 0 }}'); "
              "[ $now -le $most ] || most=$now; sleep 0.2; done; echo $most",
              timeout=120,
          )
          print(f"RESULT a file of 200 MB counted as at most {int(counted) / 1024} MB while it grew")
          assert int(counted) < 205 << 10, counted
          vm.wait_until_succeeds(f"test $(stat -c %s /appdata/apps/writer/data/fill) = {200 * 2**20}", timeout=120)
          found = events()
          assert found["writer"] == found["disk"] == [], found
          assert (container("writer"), container("disk")) == same
          assert vm.succeed("docker inspect -f '{{.RestartCount}}' app-writer app-disk").split() == ["0", "0"]
          api("DELETE", "/apps/writer")

      with case("disk speed: writing"):
          alone = probe("quiet", "/sync")
          disk_speed("/write", "wbytes", 10 * 2**20, alone)
    '';
  };

  limits-disk-speed = test {
    script = address: ''
      ${disk address}
      deploy_new(("quiet", "?owner=7"), ("disk", "?owner=70&memory_mb=64"))
      slice = slice_of(70)

      with case("each of the two disks has a speed"):
          assert len(vm.succeed(f"cat /sys/fs/cgroup/apps.slice/apps-u70.slice/{slice}/io.max").splitlines()) == 2

      # What /read reads: three times what fits in its memory, so that it comes from
      # the disk. Written by the VM, which has no limit.
      vm.succeed("head -c 200M /dev/urandom > /appdata/apps/disk/data/fill", "sync", "echo 3 > /proc/sys/vm/drop_caches")
      alone = probe("quiet", "/sync")
      with case("disk speed: small writes"):
          disk_speed("/syncs", "wios", 200, alone)
      with case("disk speed: reading"):
          disk_speed("/read", "rbytes", 20 * 2**20, alone)
    '';
  };

  limits-reboot = test {
    script = address: ''
      deploy_new(("quiet", "?owner=7"), ("single", "?owner=20"), ("mistake", "?owner=23"), ("crew", "?owner=40&owner_memory_mb=512"))
      get("quiet", "/keep?text=precious")
      limits("single", owner=20, limits={"milli_cpu": 4000})

      with case("an app that keeps dying is stopped, and its visitors are told"):
          order("mistake", "/doom")
          # Docker waits twice as long after each death. Restarting it by hand
          # begins afresh, so that ten don't take a minute.
          vm.wait_until_succeeds("test $(docker inspect -f '{{.RestartCount}}' app-mistake) -ge 5", timeout=60)
          vm.succeed("docker restart app-mistake")
          for _ in range(300):
              if of(api("GET", "/usage"), "mistake")["crashed"]:
                  break
              time.sleep(0.3)
          # Once. It may die again before the worker has stopped it.
          found = of(usage(), "mistake")["events"]
          assert [e["value"] >= 10 for e in found if e["kind"] == "crashes"] == [True], found
          assert "kept crashing" in get("mistake")
          assert "dying, as told" in api("GET", "/apps/mistake/logs")["log"]
          vm.fail("docker container inspect app-mistake")

      with case("limits last through a reboot"):
          vm.succeed("sync")
          vm.shutdown()
          vm.start()
          back("quiet")
          client.wait_until_succeeds("nc -z ${address} 8444", timeout=120)
          vm.wait_until_succeeds("grep -x '400000 100000' /sys/fs/cgroup/apps.slice/apps-u20.slice/apps-u20-a*.slice/cpu.max", timeout=60)
          vm.wait_until_succeeds(f"grep -x {512 * 2**20} /sys/fs/cgroup/apps.slice/apps-u40.slice/memory.high", timeout=60)
          assert vm.succeed("cat /sys/fs/cgroup/apps.slice/memory.max").strip() != "max"
          assert "precious" in get("quiet", "/note")
          assert "kept crashing" in get("mistake")
          vm.succeed("rm /appdata/apps/mistake/data/die")
          api("POST", "/apps/mistake/start")
          assert get("mistake") == "ok\n" and not of(usage(), "mistake")["crashed"]
    '';
  };
}
