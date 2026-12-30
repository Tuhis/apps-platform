# What one app, or a build, may use of the network: bytes each way, and
# connections to the outside (docs/07-resource-limits.md, D8).
#
# A container is known by its bridge, which it can't choose, and every bridge has
# the limits from its first packet. As in firewall.nix, any interface that isn't
# the uplink or loopback is a container's.
#
# Not in firewall.nix's table: that one is made anew whenever a deploy changes
# it, and the kernel would forget which connections it has counted. This table
# is only replaced when it changes itself.
{ pkgs, ... }:
let
  notContainers = ''{ "lo", "en*", "eth*" }'';
  rules = pkgs.writeTextFile {
    name = "apps-limits.nft";
    # As NixOS does for the firewall's: a mistake fails the build, not the VM.
    checkPhase = ''
      LD_PRELOAD=${pkgs.buildPackages.lklWithFirewall.lib}/lib/liblkl-hijack.so \
        ${pkgs.buildPackages.nftables}/bin/nft --check --file $target
    '';
    text = ''
      table inet apps-limits
      delete table inet apps-limits
      table inet apps-limits {
        # All have room for far more bridges than there can be. Those of bytes and new
        # connections forget one after a minute without traffic.
        set sent {
          type ifname
          size 4096
          flags dynamic,timeout
          timeout 1m
        }
        set received {
          type ifname
          size 4096
          flags dynamic,timeout
          timeout 1m
        }
        set opening {
          type ifname
          size 4096
          flags dynamic,timeout
          timeout 1m
        }
        set open {
          type ifname
          size 65535
          flags dynamic
        }
        # The worker reads how many were refused here (internal/worker/refused.go).
        set refused {
          type ifname
          size 65535
          flags dynamic
          counter
        }

        # A question to a DNS server is over when it is answered, but the kernel
        # can't know, and would count it as open for half a minute.
        ct timeout dns {
          protocol udp
          l3proto ip
          policy = { unreplied : 5s, replied : 5s }
        }

        # 100 Mbit/s each way, on the bridge itself, so all ways are counted: to and
        # from the internet, and the answers to visitors.
        chain from-app {
          type filter hook prerouting priority raw; policy accept;
          iifname ${notContainers} accept
          update @sent { iifname limit rate over 12500 kbytes/second burst 2500 kbytes } drop
        }
        chain to-app {
          type filter hook postrouting priority raw; policy accept;
          oifname ${notContainers} accept
          update @received { oifname limit rate over 12500 kbytes/second burst 2500 kbytes } drop
        }

        # After firewall.nix's chain, so what that refuses isn't counted.
        chain connections {
          type filter hook forward priority filter - 5; policy accept;
          iifname ${notContainers} accept
          ct state != new accept
          udp dport 53 ct timeout set "dns"
          # A closed connection stays in the kernel's table for a while and isn't
          # counted as open. Too quick ones wait: TCP asks again after a second.
          update @opening { iifname limit rate over 100/second burst 500 packets } drop
          # The worker's reports say this number too (maxConnections).
          update @open { iifname ct count over 512 } goto refuse
        }
        chain refuse {
          update @refused { iifname }
          meta l4proto tcp reject with tcp reset
          drop
        }
      }
    '';
  };
  load = "${pkgs.nftables}/bin/nft -f ${rules}";
in
{
  systemd.services.apps-network-limits = {
    description = "Limits what each app uses of the network";
    wantedBy = [ "multi-user.target" ];
    before = [ "docker.service" ];
    after = [ "nftables.service" ];
    # Never without the table while it changes.
    reloadIfChanged = true;
    serviceConfig = {
      Type = "oneshot";
      RemainAfterExit = true;
      ExecStart = load;
      ExecReload = load;
    };
  };

  # Room for all: each of 200 apps can have 512 open, 500 opened at once, and the
  # closed ones of 10 seconds at 100 a second. About 130 MB if it is ever full.
  boot.kernelModules = [ "nf_conntrack" ];
  boot.kernel.sysctl = {
    "net.netfilter.nf_conntrack_max" = 524288;
    "net.netfilter.nf_conntrack_buckets" = 131072;
    "net.netfilter.nf_conntrack_tcp_timeout_time_wait" = 10;
  };
}
