# Pull-based deploys: comin polls this repo's main and switches to it. The repo
# is public, so the VM needs no credential for it.
{ config, ... }:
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
}
