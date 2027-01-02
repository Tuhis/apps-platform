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
    # For gVisor alone. It releases every week or more often, and a stable
    # branch of nixpkgs mostly keeps the version that it started with.
    nixpkgs-gvisor.url = "github:NixOS/nixpkgs/nixos-unstable";
    comin = {
      url = "github:nlewo/comin/v0.14.0";
      inputs.nixpkgs.follows = "nixpkgs";
    };
  };

  outputs =
    {
      self,
      nixpkgs,
      nixpkgs-gvisor,
      comin,
    }:
    let
      system = "x86_64-linux";
      # The system and the tests must both use it, or the tests would try
      # another gVisor than the one that runs.
      overlay = _: _: { inherit (nixpkgs-gvisor.legacyPackages.${system}) gvisor; };
      pkgs = nixpkgs.legacyPackages.${system}.extend overlay;

      apps = nixpkgs.lib.nixosSystem {
        inherit system;
        modules = [
          { nixpkgs.overlays = [ overlay ]; }
          comin.nixosModules.comin
          ./modules/base.nix
          ./modules/disks.nix
          ./modules/comin.nix
          ./modules/firewall.nix
          ./modules/network-limits.nix
          ./modules/containers.nix
          ./modules/metrics.nix
          ./modules/worker.nix
          ./modules/audit.nix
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

      # The VMs of the tests don't wait for the Go tests in the packages: they run
      # beside them, see .github/workflows/vm.yml.
      quick = pkgs.extend (_: _: { withoutGoTests = true; });
      test =
        name: file:
        quick.testers.runNixOSTest {
          imports = [ file ];
          inherit name;
          defaults = ./tests/clock.nix;
        };
      # A file with several, by their names.
      tests =
        file:
        nixpkgs.lib.mapAttrs test (
          import file {
            pkgs = quick;
            inherit (nixpkgs) lib;
          }
        );
    in
    {
      nixosConfigurations = { inherit apps; };

      packages.${system} = {
        inherit diskImage;
        inherit (import ./packages.nix { inherit pkgs; }) publisher homeBuilder; # for tests, not for the VM
        # As checks.system, without the Go tests. For CI, which runs those beside it.
        quickSystem =
          (apps.extendModules {
            modules = [ { nixpkgs.overlays = [ (_: _: { withoutGoTests = true; }) ]; } ];
          }).config.system.build.toplevel;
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
        isolation = test "isolation" ./tests/isolation.nix;
      }
      // tests ./tests/secrets.nix
      // tests ./tests/worker.nix
      // tests ./tests/limits.nix
      // tests ./tests/network-limits.nix
      // tests ./tests/home.nix;
    };
}
