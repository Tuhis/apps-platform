#!/usr/bin/env bash
# Says whether HEAD should be a release of the home worker, and which: prints
# `version=` and `previous=`, or nothing. As for the publisher, the titles of what was
# merged decide: fix is a patch, feat a minor and ! a major version. Only commits count
# that changed what is in a release, so other commits make none.
#
# Not release-please: it sees only commits below one directory, and most of this program
# is in internal/, which the worker in the VM shares.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"
if [ -n "${PATHS:-}" ]; then # the test's
  read -ra paths <<< "$PATHS"
else
  module=$(go list -m)
  # In a variable first: in <(…) a failure would be lost.
  packages=$(go list -deps -f '{{if not .Standard}}{{.ImportPath}}{{end}}' ./cmd/home-worker | sed "s|^$module/||" | grep -v '^cmd/')
  mapfile -t paths <<< "$packages"
  paths+=(go.mod plugin/templates/go cmd/home-worker/{main.go,Dockerfile,release.sh,verify} cmd/home-worker/apps-home{.service,-update.service,-update.timer})
  for p in "${paths[@]}"; do [ -e "$p" ] || { echo "There is no $p" >&2; exit 1; }; done
fi
previous=$(git tag --list 'home-worker/v*' | sed -nE 's|^home-worker/v([0-9]+\.[0-9]+\.[0-9]+)$|\1|p' | sort -t. -k1,1n -k2,2n -k3,3n | tail -n 1)
since=
if [ -n "$previous" ]; then
  # A later commit has been released already.
  git merge-base --is-ancestor "home-worker/v$previous" HEAD || exit 0
  since=home-worker/v$previous..
fi
# Its zero bytes don't fit in a variable.
log=$(mktemp)
trap 'rm -f "$log"' EXIT
git log -z --format=%B "${since}HEAD" -- "${paths[@]}" ':(exclude)*_test.go' ':(exclude)*/testdata/*' > "$log"
step=0
while IFS= read -r -d '' message; do
  title=${message%%$'\n'*}
  if [[ $title =~ ^[a-z]+(\([^\)]*\))?!: ]] || grep -qE '^BREAKING[ -]CHANGE: ' <<< "$message"; then
    step=3
  elif [[ $title =~ ^feat(\([^\)]*\))?: ]]; then
    step=$((step > 2 ? step : 2))
  elif [[ $title =~ ^fix(\([^\)]*\))?: ]]; then
    step=$((step > 1 ? step : 1))
  fi
done < "$log"
[ $step != 0 ] || exit 0
IFS=. read -r major minor patch <<< "${previous:-0.0.0}"
[ -n "$previous" ] || step=3 # the first is 1.0.0
case $step in
  3) version=$((major + 1)).0.0 ;;
  2) version=$major.$((minor + 1)).0 ;;
  1) version=$major.$minor.$((patch + 1)) ;;
esac
printf 'version=%s\nprevious=%s\n' "$version" "$previous"
