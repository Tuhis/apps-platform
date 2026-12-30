# What containers, and the VM itself, may open connections to.
#
# The network outside the VM enforces the same outbound rules, and is the control
# that counts: this one can be switched off by whoever gets root here. It adds
# what only the guest can see: containers may not reach the VM or each other.
#
# Its own nftables table with an early hook. A drop there is final, so neither
# Docker's rules nor the NixOS firewall can let a packet through that this one
# refuses.
{
  networking.nftables = {
    enable = true;
    tables.apps-guard = {
      family = "inet";
      content = ''
        # Everything that isn't the internet.
        set private {
          type ipv4_addr
          flags interval
          elements = {
            0.0.0.0/8, 10.0.0.0/8, 100.64.0.0/10, 127.0.0.0/8, 169.254.0.0/16,
            172.16.0.0/12, 192.0.0.0/24, 192.168.0.0/16, 198.18.0.0/15,
            224.0.0.0/3
          }
        }
        set resolvers {
          type ipv4_addr
          elements = { 1.1.1.1, 9.9.9.9 }
        }

        chain internet {
          ip daddr @resolvers udp dport 53 accept
          ip daddr @resolvers tcp dport 53 accept
          ip daddr @private counter drop
          meta nfproto ipv6 counter drop
          tcp dport { 80, 443 } accept
          udp dport 443 accept
          counter drop
        }

        # To the VM. Any interface that isn't the uplink or loopback is a
        # container's, so an unexpected one is refused, not let in.
        chain input {
          type filter hook input priority filter - 10; policy accept;
          ct state established,related accept
          iifname "lo" accept
          iifname "en*" accept
          iifname "eth*" accept
          counter drop
        }

        # The uplink's MTU is smaller than Docker's 1500. A server is told that a
        # packet was too large with an ICMP message, which many never get: the
        # connection opens and then hangs. So a container's connections ask for
        # packets that fit. This accepts nothing: the chain below still decides.
        chain mss {
          type filter hook forward priority mangle; policy accept;
          oifname { "en*", "eth*" } tcp flags syn tcp option maxseg size set rt mtu
        }

        # Through the VM: from a container to the uplink, and nothing else.
        chain forward {
          type filter hook forward priority filter - 10; policy drop;
          ct state established,related accept
          iifname "en*" counter drop
          iifname "eth*" counter drop
          oifname "en*" goto internet
          oifname "eth*" goto internet
          counter drop
        }

        # From the VM itself, which includes rootless build steps. Renewing the
        # DHCP lease is the one thing it needs from a private address.
        chain output {
          type filter hook output priority filter - 10; policy accept;
          ct state established,related accept
          udp sport 68 udp dport 67 accept
          oifname "en*" goto internet
          oifname "eth*" goto internet
        }
      '';
    };
  };

  # Bridged traffic between two containers on one network must pass the forward
  # chain too.
  boot.kernelModules = [ "br_netfilter" ];
  boot.kernel.sysctl."net.bridge.bridge-nf-call-iptables" = 1;
}
