{ pkgs, ... }:
let
  probe = pkgs.dockerTools.buildImage { name = "probe"; tag = "latest"; copyToRoot = [ pkgs.busybox (pkgs.writeTextDir "www/index.html" "hello") ]; config.Cmd = [ "/bin/httpd" "-f" "-p" "8080" "-h" "/www" ]; };
  node = audit: { lib, ... }: {
    imports = map (m: ../modules/${m}.nix) ([ "base" "disks" "firewall" "containers" "metrics" ] ++ lib.optional audit "audit");
    systemd.services."serial-getty@ttyS0".enable = lib.mkForce false;
    environment.systemPackages = [ pkgs.wrk ];
    virtualisation = {
      memorySize = 2048; cores = 4;
      emptyDiskImages = [ { size = 4096; driveConfig.deviceExtraOpts.serial = "data"; } { size = 1024; driveConfig.deviceExtraOpts.serial = "appdata"; } ];
      fileSystems = { inherit ((import ../modules/disks.nix { inherit pkgs; }).fileSystems) "/data" "/appdata"; };
    };
  };
in {
  name = "audit-cost";
  nodes = { plain = node false; audited = node true; };
  testScript = ''
    import re, statistics
    start_all()
    both = [plain, audited]
    for m in both:
        m.wait_for_unit("docker.service"); m.wait_for_unit("multi-user.target")
        m.succeed("docker load < ${probe}", "docker network create a", "docker run -d --name app --network a -p 127.0.0.1:20001:8080 probe")
        m.wait_until_succeeds("curl -sf http://127.0.0.1:20001/")
    print("#### state", plain.execute("grep -c audit=1 /proc/cmdline")[1], audited.succeed("grep -c audit=1 /proc/cmdline; systemctl is-active auditd; cat /proc/$(pgrep -f ^runsc-sandbox | head -1)/status | grep Seccomp"))
    rps = {plain: [], audited: []}; lat = {plain: [], audited: []}
    for i in range(9):
        for m in (both if i % 2 else both[::-1]):
            out = m.succeed("wrk -t2 -c4 -d4s http://127.0.0.1:20001/index.html")
            if i: rps[m].append(float(re.search(r"Requests/sec:\s+([\d.]+)", out)[1]))
            out = m.succeed("t=$(date +%s%N); for i in $(seq 100); do curl -s -o /dev/null http://127.0.0.1:20001/; done; echo $((($(date +%s%N)-t)/100000))")
            if i: lat[m].append(float(out))
    for what, r in [("requests/s", rps), ("us per curl", lat)]:
        a, b = statistics.median(r[plain]), statistics.median(r[audited])
        print(f"#### {what}: plain {a:.0f} {[round(x) for x in r[plain]]} audited {b:.0f} {[round(x) for x in r[audited]]} = {100*(b/a-1):+.1f} %")
    for m in both:
        print("#### journal", m.succeed("journalctl --disk-usage; journalctl _TRANSPORT=audit -o cat --no-pager | awk '{print $1}' | sort | uniq -c | sort -rn | head -12"))
  '';
}
