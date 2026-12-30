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
      for i in range(21):
          for audited in ([False, True] if i % 2 else [True, False]):
              vm.succeed("auditctl -d never,task || true" if audited else "auditctl -a never,task || auditctl -l | grep never,task")
              vm.succeed("systemctl restart apps-caddy; docker restart -t 1 app-loud")
              client.wait_until_succeeds(f"curl -sf {host} {url}/ >/dev/null", timeout=60)
              time.sleep(1)
              out = client.succeed(f"curl -sS -m 120 -o /dev/null -w '%{{speed_download}}' {host} '{url}/big?mb=40'")
              if i:
                  speed[audited].append(float(out) / 1e6)
      print("#### state", vm.succeed("auditctl -s; auditctl -l"))
      pairs = [b / a - 1 for a, b in zip(speed[False], speed[True])]
      print(f"#### MB/s: audited {100*statistics.mean(pairs):+.2f} % +- {200*statistics.stdev(pairs)/len(pairs)**.5:.2f}, median {100*statistics.median(pairs):+.2f} %")
      print(f"#### plain {[round(x, 1) for x in speed[False]]} audited {[round(x, 1) for x in speed[True]]}")
    '';
}
