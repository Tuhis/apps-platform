#!/bin/sh
# Makes what `apps-home prepared` takes: the Go image that the template's Dockerfile
# begins with, with the template's libraries compiled in it (docs/20-home-apps.md, "The
# builder, measured"). On the same kind of processor as it is for.
#
#   cmd/home-worker/prepare-go.sh <tar to write>
set -eu
out=$(realpath -m "$1")
template=$(realpath "$(dirname "$0")/../../plugin/templates/go")
from=$(sed -n 's/^FROM \([^ ]*\).*/\1/p' "$template/Dockerfile" | head -n 1)
tmp=$(mktemp -d)
builder=apps-home-prepare-$$
trap 'docker buildx rm "$builder" > /dev/null 2>&1 || true; rm -rf "$tmp"' EXIT

# Without the archives, which aren't needed once they are unpacked.
cat > "$tmp/Dockerfile" <<END
FROM $from
RUN --mount=type=bind,target=/template,rw cd /template \\
  && CGO_ENABLED=0 go build -mod=mod -ldflags="-s -w" -o /dev/null . \\
  && find /go/pkg/mod/cache/download -name '*.zip' -delete
END
# As in internal/homeworker/build.sh.
printf '[registry."docker.io"]\n  mirrors = ["mirror.gcr.io"]\n' > "$tmp/buildkitd.toml"
# Docker's own builder can't write an OCI layout everywhere.
docker buildx create --name "$builder" --driver docker-container --buildkitd-config "$tmp/buildkitd.toml" > /dev/null
docker buildx build --builder "$builder" --provenance=false --file "$tmp/Dockerfile" --output "type=oci,tar=false,dest=$tmp/layout" "$template"
printf %s "$from" > "$tmp/layout/name"
# Nothing but what belongs to the image.
tar -cf "$out" -C "$tmp/layout" name index.json oci-layout blobs
