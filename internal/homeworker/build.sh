# Runs one build, as an ordinary user in BuildKit's own image: the source as .tar.gz
# on stdin, the image on stdout, the log on stderr. CACHE_MB is how much of the cache
# stays. Exit code 97 says that the builder didn't start.
set -eu
src=$HOME/src log=$HOME/buildkitd.log addr=unix://$XDG_RUNTIME_DIR/buildkit/buildkitd.sock
mkdir -p "$src"
# -m gives each file the time of now. BuildKit keeps the files of earlier builds, also of
# other apps, and takes one for the same if its name, size and time are.
if ! tar -xzmf - -C "$src"; then
  echo "The upload is not a complete .tar.gz archive." >&2
  exit 1
fi
if [ ! -f "$src/Dockerfile" ]; then
  echo "There is no Dockerfile at the top of the upload. It has: $(ls "$src" | head -20 | tr '\n' ' ')" >&2
  exit 1
fi
# Docker Hub limits anonymous downloads for each address. Google's copy of it doesn't,
# and Hub is the fallback. Steps would ask another name server, which the rule refuses.
cat > "$HOME/buildkitd.toml" << 'END'
[registry."docker.io"]
  mirrors = ["mirror.gcr.io"]
[dns]
  nameservers = ["1.1.1.1", "9.9.9.9"]
END

# A step can see and end the builder's processes, as there is no sandbox of their own
# without more rights. It is the same build's, and this container ends with it.
rootlesskit buildkitd --config "$HOME/buildkitd.toml" --addr "$addr" --oci-worker-no-process-sandbox > "$log" 2>&1 &
daemon=$!
i=0
until buildctl --addr "$addr" debug workers > /dev/null 2>&1; do
  i=$((i + 1))
  if [ $i -gt 200 ] || ! kill -0 $daemon 2> /dev/null; then
    echo "The builder did not start:" >&2
    tail -n 20 "$log" >&2
    exit 97
  fi
  sleep 0.3
done

# Base images that are here with more in them than elsewhere, such as Go's with the
# template's libraries.
set --
for p in /prepared/*; do
  [ -f "$p/digest" ] || continue
  n=$(basename "$p")
  set -- "$@" --oci-layout "ready-$n=$p/layout" --opt "context:$(cat "$p/name")=oci-layout://ready-$n@$(cat "$p/digest")"
done

# No name: the home worker refuses an image that has one (internal/image).
# Uncompressed, so that the size it counts is the size on disk.
code=0
buildctl --addr "$addr" build --progress=plain --frontend dockerfile.v0 --local context="$src" --local dockerfile="$src" \
  "$@" --opt label:apps.home.image= --output type=docker,compression=uncompressed,force-compression=true || code=1
exec >&-
buildctl --addr "$addr" prune --all --keep-storage "$CACHE_MB" > /dev/null 2>&1 || true
# It writes down what it has before it ends.
kill $daemon 2> /dev/null || true
wait $daemon 2> /dev/null || true
exit $code
