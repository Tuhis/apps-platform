# What auditing costs a big answer, on the way that visitors take. Tasks that start
# while a "never,task" rule is loaded aren't audited, so one VM can do both, in turn.
{ pkgs, lib, ... }:
let
  inherit (import ./common.nix { inherit pkgs lib; }) prelude vm client;
  load = pkgs.buildGoModule {
    name = "load";
    src = ./load;
    vendorHash = null;
    env.CGO_ENABLED = 0;
  };
  source = pkgs.runCommand "source.tar.gz" { } ''
    mkdir a && cp ${load}/bin/load a/
    printf 'FROM scratch\nCOPY load /load\nCMD ["/load"]\n' > a/Dockerfile
    tar czf $out --owner=0 --group=0 -C a .
  '';
in
{
  name = "audit-cost";
  nodes = { inherit vm client; };
  testScript =
    { nodes, ... }:
    ''
      import statistics

      ${prelude nodes}
      deploy("loud", 1, "${source}")
      url = "http://${nodes.vm.networking.primaryIPAddress}:8080"
      host = "-H 'Host: loud.apps.tuhis.fi'"
      speed = {False: [], True: []}
      app = {False: [], True: []}
      whole = {False: [], True: []}
      def cpu():
          """Of the app and of the whole VM, in ms."""
          a, b = vm.succeed("awk '/usage_usec/ {print $2}' /sys/fs/cgroup/apps.slice/cpu.stat; awk '/^cpu / {print $2+$3+$4+$7+$8}' /proc/stat").split()
          return int(a) / 1000, int(b) * 10
      for i in range(26):
          for audited in ([False, True] if i % 2 else [True, False]):
              vm.succeed("auditctl -d never,task || true" if audited else "auditctl -a never,task || auditctl -l | grep never,task")
              vm.succeed("systemctl restart apps-caddy; docker restart -t 1 app-loud")
              client.wait_until_succeeds(f"curl -sf {host} {url}/ >/dev/null", timeout=60)
              time.sleep(1)
              before = cpu()
              out = client.succeed(f"curl -sS -m 120 -o /dev/null -w '%{{speed_download}}' {host} '{url}/big?mb=40'")
              if i:
                  after = cpu()
                  speed[audited].append(float(out) / 1e6)
                  app[audited].append((after[0] - before[0]) / 40)
                  whole[audited].append((after[1] - before[1]) / 40)
      print("#### state", vm.succeed("auditctl -s; auditctl -l"))
      for what, r in [("MB/s", speed), ("ms of CPU per MB, the app", app), ("ms of CPU per MB, the VM", whole)]:
          pairs = [b / a - 1 for a, b in zip(r[False], r[True])]
          print(f"#### {what}: audited {100*statistics.mean(pairs):+.2f} % +- {200*statistics.stdev(pairs)/len(pairs)**.5:.2f}, median {100*statistics.median(pairs):+.2f} %, medians {statistics.median(r[False]):.1f} and {statistics.median(r[True]):.1f}")
          print(f"#### plain {[round(x, 1) for x in r[False]]} audited {[round(x, 1) for x in r[True]]}")
    '';
}
