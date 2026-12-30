# Pull-based deploys: comin polls this repo's main and switches to it. The repo
# is public, so the VM needs no credential for it.
{
  config,
  lib,
  pkgs,
  ...
}:
{
  services.comin = {
    enable = true;
    hostname = config.networking.hostName;
    repositorySubdir = "nixos";
    remotes = [
      {
        name = "origin";
        url = "https://github.com/Tuhis/apps-platform.git";
        branches.main.name = "main";
      }
    ];
    exporter = {
      port = 4243;
      openFirewall = true;
    };
  };

  # comin keeps the branches that GitHub has deleted. Git can't hold both "x" and
  # "x/y", so an old "x" would make it fail to fetch anything once there is an "x/y".
  systemd.services.comin-prune = {
    description = "Forget the branches that the remote has deleted";
    startAt = "hourly";
    serviceConfig = {
      Type = "oneshot";
      ExecStart = "${lib.getExe pkgs.gitMinimal} --git-dir=/var/lib/comin/repository remote prune origin";
    };
  };
}
