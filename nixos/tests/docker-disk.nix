# The disk for /data that the tests' VM starts with: formatted, and with the
# builder's image in Docker. Loading that took 11 to 23 seconds of each test.
# Built by a VM that has nothing else, so that a change to the worker or to the
# other modules doesn't build it again.
#
# secrets-loss starts a second time with empty disks, and so tests that the
# worker's service loads the image by itself.
{ pkgs, lib }:
let
  inherit (import ../packages.nix { inherit pkgs; }) builderImage;
  docker = (import ../modules/containers.nix { inherit pkgs; }).virtualisation.docker.daemon.settings;
  disk = (
    pkgs.testers.runNixOSTest {
      name = "docker-disk";
      defaults = ./clock.nix;
      nodes.vm = {
        virtualisation = {
          memorySize = 2048;
          cores = 4;
          emptyDiskImages = [
            {
              size = 16384;
              driveConfig.deviceExtraOpts.serial = "data";
            }
          ];
          fileSystems = {
            inherit ((import ../modules/disks.nix { inherit pkgs; }).fileSystems) "/data";
          };
          docker = {
            enable = true;
            daemon.settings = { inherit (docker) data-root features; };
          };
        };
        systemd.services.docker.unitConfig.RequiresMountsFor = [ "/data" ];
        systemd.sockets.docker.unitConfig.RequiresMountsFor = [ "/data" ];
      };
      testScript = ''
        import os, subprocess

        vm.wait_for_unit("docker.service")
        vm.succeed("mountpoint /data", "docker load -q < ${builderImage}", timeout=300)
        # What makes this daemon itself, and not another one.
        vm.succeed("systemctl stop docker.socket docker.service", "rm -f /data/docker/engine-id", "umount /data")
        vm.shutdown()
        subprocess.run(
            ["${pkgs.qemu_test}/bin/qemu-img", "convert", "-O", "qcow2", str(vm.state_dir / "empty0.qcow2"), os.environ["out"] + "/data.qcow2"],
            check=True,
        )
      '';
    }
  );
in
{
  # For a test script, before the VM starts.
  use = ''
    import subprocess
    if not (vm.state_dir / "empty0.qcow2").exists():
        subprocess.run(
            ["${pkgs.qemu_test}/bin/qemu-img", "create", "-q", "-f", "qcow2", "-F", "qcow2", "-b", "${disk}/data.qcow2", str(vm.state_dir / "empty0.qcow2")],
            check=True,
        )
  '';
  inherit disk;
}
