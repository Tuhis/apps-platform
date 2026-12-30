# The VM that runs friends' apps. comin on the VM deploys
# nixosConfigurations.apps from this repo's main, so a push here is a deploy.
# packages.containerDisk is the image a fresh root disk is imported from; it
# only matters for the first boot and for resets.
#
# This repo is public. Nothing secret, and nothing about the private network
# the VM sits in, belongs here.
{
  description = "apps: the NixOS VM that runs friends' containers";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-26.05";
    comin = {
      url = "github:nlewo/comin/v0.14.0";
      inputs.nixpkgs.follows = "nixpkgs";
    };
  };

  outputs =
    {
      self,
      nixpkgs,
      comin,
    }:
    let
      system = "x86_64-linux";
      pkgs = nixpkgs.legacyPackages.${system};

      apps = nixpkgs.lib.nixosSystem {
        inherit system;
        modules = [
          comin.nixosModules.comin
          ./modules/base.nix
          ./modules/disks.nix
          ./modules/comin.nix
          ./modules/firewall.nix
          ./modules/containers.nix
          ./modules/metrics.nix
          ./modules/worker.nix
        ];
      };

      # KubeVirt's own image module hardcodes uncompressed qcow2.
      diskImage = import "${nixpkgs}/nixos/lib/make-disk-image.nix" {
        inherit (apps) config pkgs;
        inherit (nixpkgs) lib;
        format = "qcow2-compressed";
        baseName = "apps";
        copyChannel = false;
      };
    in
    {
      nixosConfigurations = { inherit apps; };

      packages.${system} = {
        inherit diskImage;
        # containerDisk layout (/disk/<file>), which CDI's registry import
        # reads. The VM never boots from the container itself.
        containerDisk = pkgs.dockerTools.buildImage {
          name = "ghcr.io/tuhis/apps-vm";
          tag = "latest";
          copyToRoot = pkgs.runCommand "apps-disk" { } ''
            install -D -m 0444 ${diskImage}/apps.qcow2 $out/disk/apps.qcow2
          '';
        };
      };

      # What a pull request must pass: the whole system builds, and the
      # isolation and the worker hold in a booted VM.
      checks.${system} = {
        system = apps.config.system.build.toplevel;
        isolation = pkgs.testers.runNixOSTest ./tests/isolation.nix;
        worker = pkgs.testers.runNixOSTest ./tests/worker.nix;
        limits = pkgs.testers.runNixOSTest ./tests/limits.nix;
      };
    };
}
