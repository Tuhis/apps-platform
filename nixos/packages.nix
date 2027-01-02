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
        # Not what runs on creators' computers, or a change there would restart this.
        (lib.fileset.difference ../cmd ../cmd/home-worker)
        (lib.fileset.difference ../internal (
          lib.fileset.unions [
            ../internal/home
            ../internal/homeworker
          ]
        ))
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

  # For tests/home.nix only: it runs on creators' own computers, which don't get it from
  # here.
  homeWorker = pkgs.buildGoModule {
    pname = "apps-home";
    version = "0";
    src = lib.fileset.toSource {
      root = ../.;
      fileset = lib.fileset.unions [
        ../go.mod
        ../cmd/home-worker/main.go
        ../cmd/home-worker/apps-home.service
        (lib.fileset.fileFilter (f: !lib.hasSuffix "_test.go" f.name) ../internal)
      ];
    };
    vendorHash = null; # the standard library only
    subPackages = [ "cmd/home-worker" ];
    env.CGO_ENABLED = 0; # one file without libraries: see internal/homeworker/probe.go
    ldflags = [ "-X main.version=test" ];
    doCheck = false; # CI runs all Go tests beside this
    postInstall = ''
      mv $out/bin/home-worker $out/bin/apps-home
      install -D -m 0444 cmd/home-worker/apps-home.service $out/lib/systemd/system/apps-home.service
      substituteInPlace $out/lib/systemd/system/apps-home.service --replace-fail /usr/local/bin $out/bin
    '';
  };

  # What it builds with: BuildKit's image, as it is published. For tests/home.nix only.
  homeBuilder =
    let
      found = builtins.match ".*const Builder = \"([^:\"]+):([^@\"]+)@(sha256:[0-9a-f]+)\".*" (
        builtins.readFile ../internal/homeworker/builder.go
      );
    in
    pkgs.dockerTools.pullImage {
      imageName = lib.elemAt found 0;
      finalImageTag = lib.elemAt found 1;
      imageDigest = lib.elemAt found 2;
      # Renovate can't compute it. CI says what it must be: see vm.yml.
      hash = "sha256-j/OfWQtmbIrmrEMzp94mqEOiIe4O/y9EOtiQUbw6DFM="; # of BuildKit's image
    };

  # Stands for the publisher in tests/home.nix.
  homeDriver = publisher.overrideAttrs (old: {
    pname = "home-driver";
    subPackages = [ "internal/relay/drive" ];
    postPatch = ''
      install -D -m 0644 ${./tests/testdata/home-driver.go} internal/relay/drive/main.go
    '';
  });

  # For tests/secrets.nix and tests/home.nix only: what runs is the image that publisher/Dockerfile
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
        (lib.fileset.difference (lib.fileset.fileFilter (
          f: !lib.hasSuffix "_test.go" f.name
        ) ../publisher/internal) ../publisher/internal/home # for its tests only: a link to ../internal/home
        )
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
  #
  # `prepare` makes what builds start from (internal/worker/toolchain.go, docs/17).
  # Its source has a directory for each image: a Dockerfile, a file `name`, and a
  # file `final` if apps run on the image and don't only compile with it. It writes
  # /ready to stdout as a tar. That has the images, which `FROM <name>` then means,
  # and BuildKit's state with all of them unpacked. `check` tries /ready with
  # builds that have no output.
  buildScript = pkgs.writeTextFile {
    name = "apps-build";
    executable = true;
    destination = "/bin/apps-build";
    text = ''
      #!/bin/sh
      set -eu
      export HOME=/tmp TMPDIR=/work/tmp
      state=/work/buildkit
      snapshots=runc-overlayfs/snapshots/snapshots
      blobs=runc-overlayfs/content/blobs/sha256
      addr=unix:///run/buildkit/buildkitd.sock
      mkdir -p /work/src /work/tmp /run/buildkit
      if ! tar -xzf - -C /work/src; then
        echo "The upload is not a complete .tar.gz archive." >&2
        exit 1
      fi
      if [ -z "''${1:-}" ] && [ ! -f /work/src/Dockerfile ]; then
        echo "There is no Dockerfile at the top of the upload. It has: $(ls /work/src | head -20 | tr '\n' ' ')" >&2
        exit 1
      fi

      # Steps share this container's network, which the VM's firewall treats
      # like any app's. crun is what the tests cover. runc 1.4 failed under
      # gVisor 20260406, and works under 20261207. --oci-worker=true, because by
      # default BuildKit looks for runc and gives up without it.
      start() {
        buildkitd --config /etc/buildkitd.toml --addr "$addr" --root "$state" \
          --containerd-worker=false --oci-worker=true --oci-worker-binary=${lib.getExe pkgs.crun} --oci-worker-snapshotter=overlayfs --oci-worker-net=host \
          >/work/buildkitd.log 2>&1 &
        daemon=$!
        i=0
        until buildctl --addr "$addr" debug workers >/dev/null 2>&1; do
          i=$((i + 1))
          if [ $i -gt 100 ] || ! kill -0 $daemon 2>/dev/null; then
            echo "The builder did not start:" >&2
            tail -20 /work/buildkitd.log >&2
            return 1
          fi
          sleep 0.3
        done
      }
      stop() {
        kill $daemon 2>/dev/null || true
        wait $daemon || true
      }
      # The directory of the source, then buildctl's other arguments.
      build() {
        dir=$1
        shift
        buildctl --addr "$addr" build --progress=plain --frontend dockerfile.v0 \
          --local context="$dir" --local dockerfile="$dir" "$@"
      }
      # Where the prepared images are.
      prepared() {
        for i in "$1"/images/*; do
          n=$(basename "$i")
          echo "--oci-layout ready-$n=$i/layout --opt context:$(cat "$i/name")=oci-layout://ready-$n@$(cat "$i/digest")"
        done
      }

      # The large layers are only mounted, and read-only. Unpacking them is what
      # takes long. BuildKit writes to the rest, so each build has a copy.
      unprepare() {
        for n in $(ls /ready/layers); do
          umount "$state/$snapshots/$n/fs" 2>/dev/null || true
        done
        rm -rf "$state"
      }
      seed() {
        cp -a /ready/state "$state" || return 1
        for n in $(ls /ready/layers); do
          mkdir -p "$state/$snapshots/$n/fs" &&
            mount --bind "/ready/layers/$n" "$state/$snapshots/$n/fs" &&
            mount -o remount,bind,ro "$state/$snapshots/$n/fs" || return 1
        done
      }

      if [ "''${1:-}" = prepare ]; then
        out=/work/ready
        mkdir -p $out/layers $out/blobs /work/use
        start
        for d in /work/src/*; do
          i=$out/images/$(basename "$d")
          mkdir -p "$i"
          # An app's image has these layers uncompressed. To convert them takes
          # each build longer than to write them.
          how=
          [ ! -f "$d/final" ] || how=,compression=uncompressed,force-compression=true
          build "$d" --output type=oci,tar=false,dest="$i/layout$how" >&2
          cp "$d/name" "$i/name"
          grep -o 'sha256:[0-9a-f]*' "$i/layout/index.json" | head -n 1 > "$i/digest"
        done
        stop
        # From an empty state, or it would keep the steps that made the images.
        rm -rf "$state"
        start
        for d in /work/src/*; do
          printf 'FROM %s\nCOPY Dockerfile /\n' "$(cat "$d/name")" > /work/use/Dockerfile
          build /work/use $(prepared $out) >&2
        done
        stop
        for d in "$state/$snapshots"/*/fs; do
          [ "$(du -sm "$d" | cut -f1)" -gt 5 ] || continue
          mv "$d" "$out/layers/$(basename "$(dirname "$d")")"
        done
        # Both name what they hold by its hash, so once is enough.
        for f in "$state/$blobs"/* $out/images/*/layout/blobs/sha256/*; do
          mv "$f" $out/blobs/
          ln -s "/ready/blobs/$(basename "$f")" "$f"
        done
        mv "$state" $out/state
        exec tar -cf - -C /work ready
      fi

      from=
      if [ -d /ready ]; then
        if seed && start; then
          from=$(prepared /ready)
        else
          echo "Building without what was prepared." >&2
          [ "''${1:-}" != check ] || exit 1
          unprepare
        fi
      fi
      [ -n "$from" ] || start
      if [ "''${1:-}" = check ]; then
        for d in /work/src/*; do
          build "$d" $from >&2
        done
        exit
      fi
      # No name: the worker refuses an image that has one (internal/image).
      # Uncompressed, so that the size it counts is the size on disk.
      build /work/src $from --output type=docker,compression=uncompressed,force-compression=true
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

  # The base images of the plugin's templates, and for Go also what the template
  # needs, downloaded and compiled. The templates say which versions.
  toolchain =
    let
      templates = ../plugin/templates;
      # What the first FROM names. A template compiles there, or runs on it.
      from =
        template:
        let
          lines = lib.splitString "\n" (builtins.readFile (templates + "/${template}/Dockerfile"));
          name = lib.elemAt (lib.splitString " " (lib.findFirst (lib.hasPrefix "FROM ") null lines)) 1;
        in
        assert lib.hasInfix ":" name;
        name;
      go = pkgs.writeText "Dockerfile" ''
        FROM ${from "go"}
        # The archives aren't needed once they are unpacked.
        RUN --mount=type=bind,target=/template,rw cd /template \
          && CGO_ENABLED=0 go build -mod=mod -ldflags="-s -w" -o /dev/null . \
          && find /go/pkg/mod/cache/download -name '*.zip' -delete
      '';
    in
    pkgs.runCommand "apps-toolchain.tar.gz" { } ''
      mkdir -p a/{go,node,python}
      cp -r ${templates + "/go"}/{go.mod,go.sum,main.go,public} a/go/
      cp ${go} a/go/Dockerfile
      printf %s ${lib.escapeShellArg (from "go")} > a/go/name
      ${lib.concatMapStrings
        (t: ''
          printf %s ${lib.escapeShellArg (from t)} > a/${t}/name
          printf 'FROM %s\n' ${lib.escapeShellArg (from t)} > a/${t}/Dockerfile
          touch a/${t}/final
        '')
        [
          "node"
          "python"
        ]
      }
      tar czf $out --owner=0 --group=0 --mtime=@0 --sort=name -C a .
    '';
in
{
  inherit
    worker
    homeWorker
    homeDriver
    homeBuilder
    publisher
    builderImage
    toolchain
    runscOutput
    ;
}
