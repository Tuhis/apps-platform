#!/usr/bin/env bash
# Makes the files of a release of the home worker. .github/workflows/release-home.yml
# has GitHub sign the list, and try.sh installs what this makes without that.
#
#   release.sh build <version> <dir>   for this computer's kind of processor
#   release.sh image <dir>             only Go's image, which build takes if it is there
#   release.sh list <version> <dir>    of what is in the directory, for all kinds
set -euo pipefail
what=$1
dir=$(realpath -m "${!#}")
cd "$(dirname "$0")/../.."
mkdir -p "$dir"
case $(uname -m) in
  x86_64) arch=amd64 ;;
  aarch64) arch=arm64 ;;
  *) echo "There are no releases for $(uname -m)" >&2; exit 1 ;;
esac

programs() {
  docker buildx build --provenance=false --file cmd/home-worker/Dockerfile --target programs --build-arg "VERSION=$1" --output "type=local,dest=$tmp/programs" .
  # As internal/homeworker/release wants it: these five, without directories.
  tar -cf - -C "$tmp/programs" --sort=name --owner=0 --group=0 --numeric-owner --mtime=@0 \
    apps-home apps-home-verify apps-home.service apps-home-update.service apps-home-update.timer | gzip -9n > "$dir/apps-home-$arch.tar.gz"
}

image() {
  # A template's Dockerfile names it so, and then a build begins with ours.
  local name=$(sed -n 's/^FROM \([^ ]*\).*/\1/p' plugin/templates/go/Dockerfile | head -n 1)
  local go=$(sed -n 's/^FROM \([^ @]*\)@.* AS go$/\1/p' cmd/home-worker/Dockerfile)
  # golang:1.27-alpine and golang:1.27.5-alpine
  if [ "$name" != "$(sed -E 's/^(golang:[0-9]+\.[0-9]+)\.[0-9]+/\1/' <<< "$go")" ]; then
    echo "The Go template builds with $name, and cmd/home-worker/Dockerfile with $go" >&2
    exit 1
  fi
  # As in internal/homeworker/build.sh.
  printf '[registry."docker.io"]\n  mirrors = ["mirror.gcr.io"]\n' > "$tmp/buildkitd.toml"
  # Docker's own builder can't write an OCI layout everywhere.
  docker buildx create --name "$builder" --driver docker-container --buildkitd-config "$tmp/buildkitd.toml" > /dev/null
  docker buildx build --builder "$builder" --provenance=false --file cmd/home-worker/Dockerfile --target image --output "type=oci,tar=false,dest=$tmp/layout" .
  printf %s "$name" > "$tmp/layout/name"
  # Nothing but what belongs to the image.
  tar -cf "$dir/go-$arch.tar" -C "$tmp/layout" name index.json oci-layout blobs
}

tmp=$(mktemp -d)
builder=apps-home-release-$$
trap 'docker buildx rm "$builder" > /dev/null 2>&1 || true; rm -rf "$tmp"' EXIT
case $what in
  image) image ;;
  build)
    programs "$2"
    [ -e "$dir/go-$arch.tar" ] || image
    ;;
  list)
    cd "$dir"
    for f in apps-home-*.tar.gz go-*.tar; do
      printf '{"%s":{"sha256":"%s","size":%s}}\n' "$f" "$(sha256sum "$f" | cut -d' ' -f1)" "$(stat -c %s "$f")"
    done | jq -s --arg version "$2" '{version: $version, files: add}' > release.json
    ;;
  *) echo "usage: release.sh build|image|list" >&2; exit 1 ;;
esac
