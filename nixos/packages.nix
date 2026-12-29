# What this repo builds for the VM.
{ pkgs }:
let
  inherit (pkgs) lib;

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
    vendorHash = null; # the standard library only
    subPackages = [ "cmd/worker" ];
    # subPackages limits what is tested too.
    preCheck = "go vet ./... && go test ./...";
    env.CGO_ENABLED = 0;
    meta.mainProgram = "worker";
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
      # like any app's. crun, because runc 1.4 mounts tmpfs with options that
      # gVisor 20260406 doesn't know, and every step fails. --oci-worker=true,
      # because by default BuildKit looks for runc and gives up without it.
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
  inherit worker builderImage;
}
