#!/usr/bin/env bash
# Tries the home worker on this computer with the plugin's own templates, which need the
# internet, and so can't be in nixos/tests/home.nix. CI runs it on Ubuntu, for x86 and
# ARM, and it is for trying a real Raspberry Pi too. It is installed, updated and removed
# as on anybody's computer, from releases that release.sh makes here. Nothing of the
# platform is needed: nixos/tests/testdata/home-driver.go stands for it.
#
# As root, with Docker, Go, nftables, curl, jq and python3, on a computer where apps-home isn't
# installed: it removes all that it made.
set -euo pipefail
cd "$(dirname "$0")/../.."
for f in /var/lib/apps-home /etc/apps-home /usr/local/lib/apps-home /usr/local/bin/apps-home; do
  [ ! -e $f ] || { echo "apps-home is installed here already: $f" >&2; exit 1; }
done
tmp=$(mktemp -d)
result() { echo "RESULT $*"; }
fail() { echo "FAILED $*" >&2; exit 1; }
cleanup() {
  code=$?
  [ $code = 0 ] || journalctl -u apps-home -u apps-home-update --no-pager | tail -80 >&2
  if [ -e /usr/local/bin/apps-home ]; then
    apps-home disconnect > /dev/null 2>&1 || true
    apps-home uninstall --data > /dev/null 2>&1 || true
  fi
  for p in ${driver:-} ${server:-}; do kill "$p" 2> /dev/null || true; done
  docker rm -f apps-home-ordinary > /dev/null 2>&1 || true
  rm -rf "$tmp" /var/lib/apps-home /etc/apps-home publisher/internal/relay/drive
}
trap cleanup EXIT

mkdir -p publisher/internal/relay/drive
cp nixos/tests/testdata/home-driver.go publisher/internal/relay/drive/main.go
(cd publisher && CGO_ENABLED=0 go build -o "$tmp/driver" ./internal/relay/drive)
head -c 32 /dev/urandom | base64 > "$tmp/relay-key"
head -c 32 /dev/urandom | base64 > "$tmp/orders-key"
RELAY_ADDRESS=http://127.0.0.1:9001 RELAY_URL=http://127.0.0.1:9002 RELAY_KEY_FILE=$tmp/relay-key ORDERS_KEY_FILE=$tmp/orders-key "$tmp/driver" > "$tmp/driver.log" 2>&1 &
driver=$!

# Two releases. Nobody has signed them, so the program that checks it is a script, but for
# the real one's own refusal below.
releases=$tmp/releases
cmd/home-worker/release.sh build 0.0.1 "$releases/v0.0.1" > "$tmp/release.log" 2>&1 || { tail -30 "$tmp/release.log" >&2; fail "making a release"; }
mkdir "$releases/v0.0.2"
ln "$releases/v0.0.1"/go-*.tar "$releases/v0.0.2/"
cmd/home-worker/release.sh build 0.0.2 "$releases/v0.0.2" >> "$tmp/release.log" 2>&1 || { tail -30 "$tmp/release.log" >&2; fail "making a second release"; }
for v in 0.0.1 0.0.2; do
  mkdir "$tmp/$v"
  tar -xzf "$releases/v$v"/apps-home-*.tar.gz -C "$tmp/$v"
  mv "$tmp/$v/apps-home-verify" "$tmp/verify"
  printf '#!/bin/sh\n[ "$(cat "$2")" = signed ]\n' > "$tmp/$v/apps-home-verify"
  chmod +x "$tmp/$v/apps-home-verify"
  tar -czf "$(echo "$releases/v$v"/apps-home-*.tar.gz)" -C "$tmp/$v" $(ls "$tmp/$v")
  cmd/home-worker/release.sh list $v "$releases/v$v"
  printf signed > "$releases/v$v/release.sigstore.json"
done
result "a release: $(du -m "$releases/v0.0.1"/apps-home-*.tar.gz | cut -f1) MB of programs, $(du -m "$releases/v0.0.1"/go-*.tar | cut -f1) MB of Go's image"
# What GitHub signed for somebody else, and nothing at all.
if out=$("$tmp/verify" "$releases/v0.0.1/release.json" cmd/home-worker/verify/testdata/signature.json 2>&1); then fail "the real program took another's signature"; fi
grep -q "GitHub didn't sign this for https://github.com/Tuhis/apps-platform/.github/workflows/release-home.yml@refs/heads/main" <<< "$out" || fail "the real program refuses for another reason: $out"
! "$tmp/verify" "$releases/v0.0.1/release.json" "$releases/v0.0.1/release.sigstore.json" 2> /dev/null || fail "the real program took no signature"
result "a release that isn't signed for this repo is refused"

(cd "$releases" && exec python3 -m http.server --bind 127.0.0.1 9010 > /dev/null 2>&1) &
server=$!
offer() { printf '[\n  {\n    "ref": "refs/tags/home-worker/v%s"\n  }\n]\n' "$1" > "$releases/tags"; }
export APPS_HOME_TAGS=http://127.0.0.1:9010/tags APPS_HOME_FILES=http://127.0.0.1:9010/v
there() { # all that installing and using it could leave
  { find /usr/local/bin /usr/local/lib/apps-home /etc/systemd/system /etc/apps-home /var/lib/apps-home 2> /dev/null || true; } | sort
  docker ps -a --format '{{.Names}}'
  docker network ls --format '{{.Name}}'
  docker volume ls -q
  docker images --no-trunc --format '{{.Repository}}:{{.Tag}} {{.ID}}' | grep -vE '^(busybox|nginx):' | sort
  nft list tables | grep -v '^table ip raw$' # Docker's, for a port of an ordinary container
  systemctl list-units --all --plain --no-legend 'apps*'
  ls /run/systemd/system.control 2> /dev/null || true
  grep apps-home /sys/kernel/security/apparmor/profiles || true
}
there > "$tmp/before"
offer 0.0.1
for _ in $(seq 50); do curl -sf "$APPS_HOME_TAGS" > /dev/null && break; sleep 0.1; done
sh cmd/home-worker/install.sh
systemctl is-active --quiet apps-home apps-home-update.timer || fail "it isn't running after installing it"
printf '[limits]\ndisk_gb = 12\n' > /etc/apps-home/config.toml
# First without Go's image, as builds have to work then too.
mv /usr/local/lib/apps-home/current/prepared "$tmp/prepared"
systemctl restart apps-home

. /etc/os-release
result "$PRETTY_NAME, kernel $(uname -r), Docker $(docker version -f '{{.Server.Version}}'), $(nproc) processors, $(awk '/MemTotal/ {print int($2/1024)}' /proc/meminfo) MB, user namespaces restricted: $(sysctl -n kernel.apparmor_restrict_unprivileged_userns 2> /dev/null || echo no)"
for _ in $(seq 50); do apps-home status > /dev/null 2>&1 && break; sleep 0.2; done
apps-home connect http://127.0.0.1:9000 good --name try
apps-home status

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

mv "$tmp/prepared" /usr/local/lib/apps-home/current/prepared
systemctl restart apps-home
for _ in $(seq 100); do order GET /apps 2> /dev/null | grep -q '"apps"' && break; sleep 0.2; done
apps-home cache clear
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
apps-home status

app=$(docker inspect -f '{{.Id}} {{.State.StartedAt}}' apps-home-try-probe)
offer 0.0.2
begin=$(date +%s)
apps-home update
result "an update: $(($(date +%s) - begin)) s"
[ "$(apps-home version)" = 0.0.2 ] || fail "the new version doesn't run"
[ "$(docker inspect -f '{{.Id}} {{.State.StartedAt}}' apps-home-try-probe)" = "$app" ] || fail "an app was started again by the update"
for _ in $(seq 100); do order GET /apps 2> /dev/null | grep -q '"version":"0.0.2"' && break; sleep 0.2; done
answers try-probe 200 "an update"
change go
publish "go after an update" try-go "$tmp/go"
# As the timer does it, with what systemd keeps it from. It asks the real GitHub.
systemctl start apps-home-update || [ "$(systemctl show -p Result --value apps-home-update)" = exit-code ]
journalctl -u apps-home-update --no-pager -o cat | tail -5

apps-home disconnect > /dev/null
apps-home uninstall
rm -r /var/lib/apps-home /etc/apps-home # apps' data, and the file that was changed above: it leaves both
docker rm -f apps-home-ordinary > /dev/null
there > "$tmp/after"
diff "$tmp/before" "$tmp/after" || fail "removing it left something"
result "nothing is left after removing it"
