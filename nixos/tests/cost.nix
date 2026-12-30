# What auditing costs an app, on the way that visitors take. Tasks that start while
# a "never,task" rule is loaded aren't audited, so one VM can do both, in turn.
{ pkgs, lib, ... }:
let
  inherit (import ./common.nix { inherit pkgs lib; }) prelude vm client;
  source = pkgs.runCommand "source.tar.gz" { } ''
    mkdir -p bin www; cp ${pkgs.pkgsStatic.busybox}/bin/busybox bin/; ln -s busybox bin/httpd
    head -c 10000 /dev/zero | tr '\0' x > www/index.html
    printf 'FROM scratch\nCOPY bin /bin\nCOPY www /www\nCMD ["/bin/httpd", "-f", "-p", "8080", "-h", "/www"]\n' > Dockerfile
    tar czf $out --owner=0 --group=0 .
  '';
in
{
  name = "audit-cost";
  nodes = {
    inherit vm;
    client = {
      imports = [ client ];
      environment.systemPackages = [ pkgs.wrk ];
    };
  };
  testScript =
    { nodes, ... }:
    ''
      import statistics

      ${prelude nodes}
      deploy("poll", 1, "${source}")
      url = "http://${nodes.vm.networking.primaryIPAddress}:8080/"
      host = "-H 'Host: poll.apps.tuhis.fi'"
      rps = {False: [], True: []}
      one = {False: [], True: []}
      for i in range(25):
          for audited in ([False, True] if i % 2 else [True, False]):
              vm.succeed("auditctl -d never,task || true" if audited else "auditctl -a never,task || auditctl -l | grep never,task")
              vm.succeed("systemctl restart apps-caddy; docker restart -t 1 app-poll")
              client.wait_until_succeeds(f"curl -sf {host} {url} >/dev/null", timeout=60)
              time.sleep(1)
              out = client.succeed(f"wrk -t2 -c4 -d5s {host} {url}")
              pages = client.succeed(f"curl -s -o /dev/null {host} -w '%{{time_total}}\\n' '{url}?[1-200]'")
              if i:
                  rps[audited].append(float(out.split("Requests/sec:")[1].split()[0]))
                  one[audited].append(statistics.median(float(t) * 1e6 for t in pages.split()))
      print("#### state", vm.succeed("auditctl -s; auditctl -l"))
      for what, r in [("requests/s", rps), ("us per page, one at a time", one)]:
          pairs = [b / a - 1 for a, b in zip(r[False], r[True])]
          print(f"#### {what}: audited {100*statistics.mean(pairs):+.2f} % +- {200*statistics.stdev(pairs)/len(pairs)**.5:.2f}, median {100*statistics.median(pairs):+.2f} %")
          print(f"#### plain {[round(x) for x in r[False]]} audited {[round(x) for x in r[True]]}")
    '';
}
