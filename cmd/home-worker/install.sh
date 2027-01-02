#!/bin/sh
# Installs the home worker of ioio-vibe (https://github.com/Tuhis/apps-platform), which
# runs your own apps on this computer:
#
#   curl -fsSL https://raw.githubusercontent.com/Tuhis/apps-platform/main/cmd/home-worker/install.sh | sudo sh
#
# This only gets the newest program. The rest it does itself: `apps-home install` in
# internal/homeworker/release. `sudo apps-home uninstall` takes all of it away.
# It is all in a function, so that half a download does nothing.
set -eu
main() {
  tags=${APPS_HOME_TAGS:-https://api.github.com/repos/Tuhis/apps-platform/git/matching-refs/tags/home-worker/v}
  files=${APPS_HOME_FILES:-https://github.com/Tuhis/apps-platform/releases/download/home-worker/v}
  [ "$(id -u)" = 0 ] || { echo "This needs root: use sudo" >&2; exit 1; }
  [ "$(uname -s)" = Linux ] || { echo "This runs on Linux only" >&2; exit 1; }
  # A Raspberry Pi can have a kernel of 64 bits with a system of 32.
  case $(uname -m)/$(getconf LONG_BIT) in
    x86_64/64) arch=amd64 ;;
    aarch64/64) arch=arm64 ;;
    *) echo "This runs on x86 and ARM with 64 bits. Here it is $(uname -m), with $(getconf LONG_BIT)" >&2; exit 1 ;;
  esac
  version=$(curl -fsSL "$tags" | sed -n 's|.*"refs/tags/home-worker/v\([0-9]*\.[0-9]*\.[0-9]*\)".*|\1|p' | sort -t. -k1,1n -k2,2n -k3,3n | tail -n 1)
  [ -n "$version" ] || { echo "GitHub knows of no version" >&2; exit 1; }
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  curl -fsSL -o "$tmp/programs.tar.gz" "$files$version/apps-home-$arch.tar.gz"
  tar -xzf "$tmp/programs.tar.gz" -C "$tmp" --no-same-owner
  "$tmp/apps-home" install
}
main
