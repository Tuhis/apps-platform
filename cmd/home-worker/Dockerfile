# What a release of the home worker has in it (docs/20-home-apps.md, "Signed releases"),
# as release.sh builds it. Renovate raises the version of Go, which makes a release.
# The Go template's Dockerfile names the same one, without the last number.
FROM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS go

FROM go AS build
WORKDIR /src
COPY go.mod ./
COPY internal internal
COPY cmd/home-worker cmd/home-worker
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=$VERSION" -o /out/apps-home ./cmd/home-worker \
  && cd cmd/home-worker/verify \
  && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/apps-home-verify .

FROM scratch AS programs
COPY --from=build /out /
COPY cmd/home-worker/*.service cmd/home-worker/*.timer /

# What builds of the Go template begin with: Go, with the template's libraries compiled.
# Without the archives, which aren't needed once they are unpacked.
FROM go AS image
RUN --mount=type=bind,source=plugin/templates/go,target=/template,rw cd /template \
  && CGO_ENABLED=0 go build -mod=mod -ldflags="-s -w" -o /dev/null . \
  && find /go/pkg/mod/cache/download -name '*.zip' -delete
