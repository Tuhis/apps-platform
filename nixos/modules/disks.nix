# Two data disks beside root, each found by the serial set in the VM's manifest.
#
# - data: Docker images, containers and build cache. Rebuildable.
# - appdata: every app's /data and secrets. THE ONLY PRECIOUS DISK, and it has no
#   backups. XFS with project quotas, which is how each app's size limit is
#   enforced.
#
# autoFormat runs mkfs only on a disk with no filesystem signature. It never
# reformats.
{ pkgs, ... }:
{
  fileSystems."/data" = {
    device = "/dev/disk/by-id/virtio-data";
    fsType = "ext4";
    autoFormat = true;
    autoResize = true;
    options = [
      "noatime"
      # Boot without it rather than hang: SSH is how it gets fixed. Docker
      # refuses to start instead (containers.nix).
      "nofail"
    ];
  };

  fileSystems."/appdata" = {
    device = "/dev/disk/by-id/virtio-appdata";
    fsType = "xfs";
    autoFormat = true;
    autoResize = true;
    options = [
      "noatime"
      "prjquota"
      "nofail"
      # Apps write here through gVisor. Nothing on it is ever a device or a
      # setuid program for the VM itself.
      "nodev"
      "nosuid"
    ];
  };

  # For the owner, by hand: `xfs_quota -x -c 'report -p -h' /appdata`.
  environment.systemPackages = [ pkgs.xfsprogs ];
}
