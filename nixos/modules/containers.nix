# Docker with gVisor. The worker starts the apps' containers; this file sets
# what holds even if it forgets something.
{ pkgs, ... }:
let
  # Docker's embedded DNS doesn't work under gVisor on user-defined networks
  # (gvisor.dev/docs/user_guide/faq), and --dns alone doesn't help. Containers
  # get this file mounted as /etc/resolv.conf instead.
  resolvConf = pkgs.writeText "resolv.conf" ''
    nameserver 1.1.1.1
    nameserver 9.9.9.9
  '';
in
{
  virtualisation.docker = {
    enable = true;
    daemon.settings = {
      data-root = "/data/docker";
      # The worker checks an image the way this store reads it. The older one
      # goes by other parts of the archive.
      features.containerd-snapshotter = true;
      # The default, not an option to remember: a container started without
      # --runtime still gets gVisor. systrap is the platform gVisor recommends
      # inside a VM, and needs no nested virtualisation.
      default-runtime = "runsc";
      runtimes.runsc = {
        path = "${pkgs.gvisor}/bin/runsc";
        runtimeArgs = [ "--platform=systrap" ];
      };
      no-new-privileges = true;
      # No shared default network: every app gets its own. Docker's default
      # pools run out after about 30 networks, so they are small here.
      bridge = "none";
      default-address-pools = [
        {
          base = "172.30.0.0/16";
          size = 28;
        }
      ];
      ipv6 = false;
      ip6tables = false;
      log-driver = "json-file";
      log-opts = {
        max-size = "10m";
        max-file = "3";
      };
      # Containers keep running while comin updates Docker.
      live-restore = true;
    };
  };

  # Device drivers in user space. Nothing here needs them.
  boot.extraModprobeConfig = "install cuse ${pkgs.coreutils}/bin/false";

  # Without its disk, Docker would fill the root disk instead.
  systemd.services.docker.unitConfig.RequiresMountsFor = [ "/data" ];
  systemd.sockets.docker.unitConfig.RequiresMountsFor = [ "/data" ];

  environment.etc."apps/resolv.conf".source = resolvConf;
}
