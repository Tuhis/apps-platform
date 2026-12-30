# Docker with gVisor. The worker starts the apps' containers; this file sets
# what holds even if it forgets something.
{ pkgs, ... }:
let
  inherit (import ../packages.nix { inherit pkgs; }) runscOutput;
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
      # --runtime still gets gVisor.
      default-runtime = "runsc";
      # runsc, with a limit to what a container prints (cmd/runsc-output). A
      # container keeps the path that it was started with, so after an update
      # Docker still controls it with the gVisor that it runs on. No runtimeArgs:
      # see main.go there.
      runtimes.runsc.path = "${runscOutput}/bin/runsc-output";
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

  # Containers that were started when there were runtimeArgs need the script that
  # Docker wrote for those, and deletes when it starts. The worker replaces them
  # soon after, and stops them by it. Can go once the VM has booted without
  # runtimeArgs.
  systemd.services.docker = {
    # Only ever adds: Docker may have emptied its directory and then not started.
    # Then they are put back here too, because containerd runs them before Docker
    # is up. Without a script the worker can't stop some app, without Docker any.
    preStart = ''
      { mkdir -p /data/docker-runtimes &&
        { [ ! -d /data/docker/runtimes ] || {
          cp -a --update=none /data/docker/runtimes/. /data/docker-runtimes/ &&
          cp -a --update=none /data/docker-runtimes/. /data/docker/runtimes/
        }; }
      } || echo "<4>Docker's scripts for its runtimes weren't saved" >&2
    '';
    postStart = ''
      cp -a --update=none /data/docker-runtimes/. /data/docker/runtimes/ ||
        echo "<4>Docker's scripts for its runtimes weren't put back" >&2
    '';
  };

  # Without its disk, Docker would fill the root disk instead.
  systemd.services.docker.unitConfig.RequiresMountsFor = [ "/data" ];
  systemd.sockets.docker.unitConfig.RequiresMountsFor = [ "/data" ];

  environment.etc."apps/resolv.conf".source = resolvConf;
}
