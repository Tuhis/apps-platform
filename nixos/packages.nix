# What this repo builds for the VM, and the publisher for a test beside it.
{ pkgs }:
let
  inherit (pkgs) lib;

  # Only CI sets it, where the Go tests run beside what needs these. The VM
  # builds them with their tests.
  doCheck = !(pkgs.withoutGoTests or false);

  worker = pkgs.buildGoModule {
    pname = "apps-worker";
    version = "0";
    src = lib.fileset.toSource {
      root = ../.;
      fileset = lib.fileset.unions [
        ../go.mod
        ../cmd
        ../internal
      ];
    };
    inherit doCheck;
    vendorHash = null; # the standard library only
    subPackages = [ "cmd/worker" ];
    # subPackages limits what is tested too.
    preCheck = "go vet ./... && go test ./...";
    env.CGO_ENABLED = 0;
    meta.mainProgram = "worker";
  };

  # On its own, so that a change to the worker doesn't restart Docker.
  runscOutput = pkgs.buildGoModule {
    pname = "runsc-output";
    version = "0";
    src = lib.fileset.toSource {
      root = ../.;
      fileset = lib.fileset.unions [
        ../go.mod
        ../cmd/runsc-output
      ];
    };
    inherit doCheck;
    vendorHash = null;
    ldflags = [ "-X main.runsc=${pkgs.gvisor}/bin/runsc" ];
    env.CGO_ENABLED = 0;
  };

  # For tests/secrets.nix only: what runs is the image that publisher/Dockerfile
  # makes. Its own tests need a database, and the publisher workflow runs them.
  publisher = pkgs.buildGoModule {
    pname = "apps-publisher";
    version = "0";
    src = lib.fileset.toSource {
      root = ../publisher;
      fileset = lib.fileset.unions [
        ../publisher/go.mod
        ../publisher/go.sum
        ../publisher/main.go
        (lib.fileset.fileFilter (f: !lib.hasSuffix "_test.go" f.name) ../publisher/internal)
      ];
    };
    vendorHash = "sha256-dueT7ipzmqHfgON1zLGdIDyEvhr/ohEktLoeEfPQN00=";
    # In the name of what the hash is for, so that a copy from before a change of
    # go.sum isn't taken for the new one.
    goSum = ../publisher/go.sum;
    subPackages = [ "." ];
    env.CGO_ENABLED = 0;
    doCheck = false;
    meta.mainProgram = "publisher";
  };

  # Runs one build (internal/worker/build.go): the source as .tar.gz on stdin,
  # the image on stdout, the log on stderr. /work is disk-backed and limited.
  buildScript = pkgs.writeTextFile {
    name = "apps-build";
    executable = true;
    destination = "/bin/apps-build";
    text = ''
      #!/bin/sh
      set -eu
      export HOME=/tmp TMPDIR=/work/tmp
      mkdir -p /work/src /work/tmp /run/buildkit
      if ! tar -xzf - -C /work/src; then
        echo "The upload is not a complete .tar.gz archive." >&2
        exit 1
      fi
      if [ ! -f /work/src/Dockerfile ]; then
        echo "There is no Dockerfile at the top of the upload. It has: $(ls /work/src | head -20 | tr '\n' ' ')" >&2
        exit 1
      fi

      addr=unix:///run/buildkit/buildkitd.sock
      # Steps share this container's network, which the VM's firewall treats
      # like any app's. crun is what the tests cover. runc 1.4 failed under
      # gVisor 20260406, and works under 20261207. --oci-worker=true, because by
      # default BuildKit looks for runc and gives up without it.
      buildkitd --config /etc/buildkitd.toml --addr "$addr" --root /work/buildkit \
        --containerd-worker=false --oci-worker=true --oci-worker-binary=${lib.getExe pkgs.crun} --oci-worker-snapshotter=overlayfs --oci-worker-net=host \
        >/work/buildkitd.log 2>&1 &
      i=0
      until buildctl --addr "$addr" debug workers >/dev/null 2>&1; do
        i=$((i + 1))
        if [ $i -gt 100 ] || ! kill -0 $! 2>/dev/null; then
          echo "The builder did not start:" >&2
          tail -20 /work/buildkitd.log >&2
          exit 1
        fi
        sleep 0.3
      done
      # No name: the worker refuses an image that has one (imagetar.go).
      # Uncompressed, so that the size it counts is the size on disk.
      exec buildctl --addr "$addr" build --progress=plain --frontend dockerfile.v0 \
        --local context=/work/src --local dockerfile=/work/src \
        --output type=docker,compression=uncompressed,force-compression=true
    '';
  };

  # Ours, not moby/buildkit: updates come with flake.lock, and the VM needs no
  # registry to be able to build.
  builderImage = pkgs.dockerTools.buildLayeredImage {
    name = "apps-builder";
    contents = [
      buildScript
      pkgs.busybox
      pkgs.buildkit
      pkgs.dockerTools.caCertificates
      pkgs.dockerTools.fakeNss
      (pkgs.writeTextDir "etc/buildkitd.toml" ''
        # Docker Hub limits anonymous pulls per IP address, and that address is
        # the owner's home. Google's cache of it doesn't; Hub is the fallback.
        [registry."docker.io"]
          mirrors = ["mirror.gcr.io"]
      '')
    ];
    extraCommands = "mkdir -p tmp run work";
    config.Entrypoint = [ "/bin/apps-build" ];
  };
in
{
  inherit
    worker
    publisher
    builderImage
    runscOutput
    ;
}
