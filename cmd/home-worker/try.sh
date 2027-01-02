#!/usr/bin/env bash
# Tries the home worker on this computer with the plugin's own templates, which need the
# internet, and so can't be in nixos/tests/home.nix. CI runs it on Ubuntu, for x86 and
# ARM, and it is for trying a real Raspberry Pi too. Nothing of the platform is
# needed: nixos/tests/testdata/home-driver.go stands for it.
#
# As root, with Docker, Go, nftables and curl, on a computer where apps-home isn't
# installed: it removes all that it made, also /var/lib/apps-home.
set -euo pipefail
cd "$(dirname "$0")/../.."
if [ -e /var/lib/apps-home ] || [ -e /etc/apps-home ]; then
  echo "apps-home is installed here already" >&2
  exit 1
fi
tmp=$(mktemp -d)
result() { echo "RESULT $*"; }
fail() { echo "FAILED $*" >&2; exit 1; }
cleanup() {
  code=$?
  [ $code = 0 ] || journalctl -u apps-home-try --no-pager | tail -50 >&2
  "$tmp/apps-home" disconnect > /dev/null 2>&1 || true
  "$tmp/apps-home" cache clear > /dev/null 2>&1 || true
  systemctl stop apps-home-try 2> /dev/null || true
  [ -z "${driver:-}" ] || kill "$driver" 2> /dev/null || true
  docker rm -f apps-home-ordinary apps-home_build > /dev/null 2>&1 || true
  docker network rm apps-home_build > /dev/null 2>&1 || true
  nft delete table inet apps_home 2> /dev/null || true
  rm -rf "$tmp" /var/lib/apps-home /etc/apps-home publisher/internal/relay/drive
}
trap cleanup EXIT

CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=try" -o "$tmp/apps-home" ./cmd/home-worker
mkdir -p publisher/internal/relay/drive
cp nixos/tests/testdata/home-driver.go publisher/internal/relay/drive/main.go
(cd publisher && CGO_ENABLED=0 go build -o "$tmp/driver" ./internal/relay/drive)
head -c 32 /dev/urandom | base64 > "$tmp/relay-key"
head -c 32 /dev/urandom | base64 > "$tmp/orders-key"
RELAY_ADDRESS=http://127.0.0.1:9001 RELAY_URL=http://127.0.0.1:9002 RELAY_KEY_FILE=$tmp/relay-key ORDERS_KEY_FILE=$tmp/orders-key "$tmp/driver" > "$tmp/driver.log" 2>&1 &
driver=$!
mkdir -p /etc/apps-home
printf '[limits]\ndisk_gb = 12\n' > /etc/apps-home/config.toml
systemd-run --quiet --unit=apps-home-try --property=StateDirectory=apps-home --property=ProtectSystem=strict --property=RuntimeDirectory=apps-home "$tmp/apps-home" run

. /etc/os-release
result "$PRETTY_NAME, kernel $(uname -r), Docker $(docker version -f '{{.Server.Version}}'), $(nproc) processors, $(awk '/MemTotal/ {print int($2/1024)}' /proc/meminfo) MB, user namespaces restricted: $(sysctl -n kernel.apparmor_restrict_unprivileged_userns 2> /dev/null || echo no)"
for _ in $(seq 50); do "$tmp/apps-home" status > /dev/null 2>&1 && break; sleep 0.2; done
"$tmp/apps-home" connect http://127.0.0.1:9000 good --name try
"$tmp/apps-home" status

order() { # method, path, curl's other arguments
  curl -sS -m 120 -X "$1" "http://127.0.0.1:9000/orders/v1$2" "${@:3}"
}
field() { python3 -c 'import json,sys; print(json.load(sys.stdin).get(sys.argv[1], ""))' "$1"; }
for _ in $(seq 50); do order GET /apps 2> /dev/null | grep -q '"apps"' && break; sleep 0.2; done
curl -sSf -X PUT http://127.0.0.1:9000/apps -d '{"try-go":true,"try-go2":true,"try-node":true,"try-python":true,"try-static":true,"try-probe":true}'

version=0
publish() { # what it is called here, app, directory
  version=$((version + 1))
  tar -czf "$tmp/source.tar.gz" -C "$3" .
  local begin=$(date +%s%N) state=
  order PUT "/apps/$2/deployments/$version" --data-binary "@$tmp/source.tar.gz" > /dev/null
  while :; do
    order GET "/apps/$2/deployments/$version" > "$tmp/state"
    state=$(field state < "$tmp/state")
    case $state in live | failed) break ;; esac
    sleep 0.3
  done
  took=$((($(date +%s%N) - begin) / 1000000))
  field log < "$tmp/state" > "$tmp/log"
  if [ "$state" != live ]; then
    cat "$tmp/state" >&2
    fail "$1"
  fi
  code=$(curl -s -m 20 -o /dev/null -w '%{http_code}' -H "Host: $2.apps.test" -H 'X-Apps-User-Id: u' -H 'X-Apps-User: anna' http://127.0.0.1:9003/)
  result "$1: $((took / 1000)).$((took % 1000 / 100)) s, $(grep -c CACHED "$tmp/log" || true) steps from the cache, answers $code"
  [ "$code" = 200 ] || fail "$1 answers $code"
}
change() { # the same app with another line
  case $1 in
    go) echo "// $RANDOM" >> "$tmp/go/main.go" ;;
    node) echo "// $RANDOM" >> "$tmp/node/server.js" ;;
    python) echo "# $RANDOM" >> "$tmp/python/app.py" ;;
    static) echo "$RANDOM" > "$tmp/static/public/try.txt" ;;
  esac
}

cp -r plugin/templates/{go,node,python,static} "$tmp/"
for t in static python node go; do publish "$t, first" "try-$t" "$tmp/$t"; done
for t in static python node go; do change $t; publish "$t, changed" "try-$t" "$tmp/$t"; done

answers() { # app, code
  local code=$(curl -s -m 20 -o /dev/null -w '%{http_code}' -H "Host: $1.apps.test" -H 'X-Apps-User-Id: u' -H 'X-Apps-User: anna' http://127.0.0.1:9003/)
  [ "$code" = "$2" ] || fail "$1 answers $code and not $2, after $3"
}
life() { # app, its first version
  order POST "/apps/$1/rollback/$2" -f > /dev/null
  answers "$1" 200 "a rollback"
  order POST "/apps/$1/stop" -f > /dev/null
  answers "$1" 503 "stopping"
  order POST "/apps/$1/start" -f > /dev/null
  answers "$1" 200 "starting"
  order DELETE "/apps/$1" -f > /dev/null
  ! docker container inspect "apps-home-$1" > /dev/null 2>&1 || fail "$1 is there after it was deleted"
}
lives=()
for t in static:1 python:2 node:3 go:4; do life "try-${t%:*}" "${t#*:}" & lives+=($!); done
for p in "${lives[@]}"; do wait "$p" || fail "a template's life"; done
result "each template was rolled back, stopped, started and deleted"

cmd/home-worker/prepare-go.sh "$tmp/go.tar" > "$tmp/prepare.log" 2>&1 || { tail -20 "$tmp/prepare.log" >&2; fail "making Go's image"; }
result "Go's image: $(du -m "$tmp/go.tar" | cut -f1) MB"
"$tmp/apps-home" prepared "$tmp/go.tar"
"$tmp/apps-home" cache clear
publish "go with its image, empty cache" try-go "$tmp/go"
change go
publish "go with its image, changed" try-go "$tmp/go"
# What docs/20 promises, on a computer with 4 processors.
[ "$(uname -m)" != x86_64 ] || [ $took -le 15000 ] || fail "that took longer than 15 s"
publish "go with its image, another app" try-go2 "$tmp/go"

# What is refused is for nixos/tests/home.nix. Here is one of each, on another system's
# kernel and Docker.
docker run -d --name apps-home-ordinary -p 9009:80 nginx:alpine > /dev/null
here=$(hostname -I | tr ' ' '\n' | grep -E '^[0-9]+\.' | head -n 1)
docker run --rm busybox:1.37 nc -z -w 3 "$here" 9009 || fail "control: an ordinary container doesn't reach this computer"
mkdir "$tmp/probe"
cat > "$tmp/probe/Dockerfile" <<END
FROM busybox:1.37
RUN nc -z -w 3 $here 9009 && echo STEP=\$((1+1)) || echo STEP=\$((1+2)); nc -z -w 5 1.1.1.1 443 && echo NET=\$((1+1))
RUN mkdir -p /www/cgi-bin; printf '#!/bin/sh\necho; nc -z -w 3 $here 9009 && echo APP=yes || echo APP=no; nc -z -w 5 1.1.1.1 443 && echo NET=ok; id -u\n' > /www/cgi-bin/try; chmod +x /www/cgi-bin/try; echo ok > /www/index.html
CMD ["httpd", "-f", "-p", "8080", "-h", "/www"]
END
publish "what a step and an app reach" try-probe "$tmp/probe"
grep -q 'STEP=3' "$tmp/log" && grep -q 'NET=2' "$tmp/log" || { cat "$tmp/log" >&2; fail "a build step"; }
said=$(curl -s -m 20 -H 'Host: try-probe.apps.test' http://127.0.0.1:9003/cgi-bin/try | tr '\n' ' ')
[ "$said" = "APP=no NET=ok 10001 " ] || fail "an app says: $said"
result "neither a build step nor an app reaches the computer, and both reach the internet"
"$tmp/apps-home" status
