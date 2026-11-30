#!/bin/sh
# SPDX-License-Identifier: AGPL-3.0-or-later
# CI: test a locally built Seekgo image the way a host runs it, with the
# settings of compose.yaml. Needs docker with the compose plugin, jq and
# curl. Run from the repo root on the runner:
#
#   sh .github/scripts/image-test.sh seekgo:ci
#
# WANT_VERSION and WANT_REVISION, when set, are compared with the image's
# version and revision labels.
set -eu

img=${1:?usage: image-test.sh IMAGE}
project=seekgo-ci

# CI never talks to a search engine: every start sends engine requests to a
# proxy on a closed port, so Mojeek's handshake at start fails at once.
proxy=http://127.0.0.1:9

tmp=$(mktemp -d)
cid=
dc() { docker compose -p "$project" -f compose.yaml -f "$tmp/ci.yaml" "$@"; }
cleanup() {
	dc down -v >/dev/null 2>&1 || true
	rm -rf "$tmp"
}
trap cleanup EXIT

fail() {
	echo "image-test: $*" >&2
	if [ -n "$cid" ]; then
		docker logs "$cid" >&2 || true
	fi
	exit 1
}

# --- what the image says it is ----------------------------------------------
docker image inspect "$img" >"$tmp/image.json"
jq -e '.[0].Config
	| .User == "65532:65532"
	and .Entrypoint == ["/seekgo"]
	and .Healthcheck.Test == ["CMD", "/seekgo", "-healthcheck"]
	and (.Env | index("SEEKGO_LISTEN=0.0.0.0:8087") != null)
	and (.ExposedPorts | has("8087/tcp"))' "$tmp/image.json" >/dev/null ||
	fail "the image's user, entrypoint, health check, SEEKGO_LISTEN or port is wrong"
label() { jq -r --arg k "org.opencontainers.image.$1" '.[0].Config.Labels[$k] // ""' "$tmp/image.json"; }
test "$(label source)" = https://github.com/gureetk/seekgo || fail "source label: $(label source)"
test "$(label licenses)" = AGPL-3.0-or-later || fail "licenses label: $(label licenses)"
test -n "$(label revision)" || fail "no revision label"
test -n "$(label version)" || fail "no version label"
if [ -n "${WANT_VERSION:-}" ]; then
	test "$(label version)" = "$WANT_VERSION" || fail "version label is $(label version), want $WANT_VERSION"
fi
if [ -n "${WANT_REVISION:-}" ]; then
	test "$(label revision)" = "$WANT_REVISION" || fail "revision label is $(label revision), want $WANT_REVISION"
fi

# --- what is in it -----------------------------------------------------------
# docker create never starts the container; export lists its filesystem.
probe=$(docker create "$img")
docker export "$probe" | tar -tvf - >"$tmp/files.txt"
docker rm "$probe" >/dev/null
awk '{ print $NF }' "$tmp/files.txt" >"$tmp/names.txt"
cat "$tmp/files.txt"
grep -qx 'seekgo' "$tmp/names.txt" || fail "no /seekgo"
grep -qx 'LICENSE' "$tmp/names.txt" || fail "no /LICENSE"
grep -Eq '^-rwxr-xr-x .* seekgo$' "$tmp/files.txt" || fail "/seekgo is not an executable file"
grep -Eq '^drwxr-x--- 65532/65532 .* var/cache/seekgo/$' "$tmp/files.txt" ||
	fail "/var/cache/seekgo is not drwxr-x--- 65532:65532"
grep -Eq '^drwxr-xr-x 0/0 .* var/$' "$tmp/files.txt" || fail "/var is not drwxr-xr-x 0:0"
grep -Eq '^drwxr-xr-x 0/0 .* var/cache/$' "$tmp/files.txt" || fail "/var/cache is not drwxr-xr-x 0:0"
if grep -Eq '^(bin|sbin|usr|lib|etc/ssl|etc/passwd)(/|$)' "$tmp/names.txt"; then
	fail "the image holds a shell, libraries, certificates or a passwd file"
fi

# --- start it with the settings of compose.yaml -------------------------------
cat >"$tmp/ci.yaml" <<EOF_CI
services:
  seekgo:
    image: $img
    pull_policy: never
    environment:
      SEEKGO_OUTBOUND_PROXY: $proxy
EOF_CI
dc config -q
dc up -d
cid=$(dc ps -q seekgo)
test -n "$cid" || fail "compose did not start the service"

i=0
while :; do
	status=$(docker inspect -f '{{.State.Health.Status}}' "$cid")
	[ "$status" = healthy ] && break
	i=$((i + 1))
	[ "$i" -lt 60 ] || fail "the health check says $status after 60 s"
	sleep 1
done
i=0
until [ "$(curl -fsS http://127.0.0.1:8087/healthz 2>/dev/null)" = ok ]; do
	i=$((i + 1))
	[ "$i" -lt 30 ] || fail "/healthz does not answer ok on 127.0.0.1:8087"
	sleep 1
done
curl -fsS http://127.0.0.1:8087/ | grep -q '<title>Seekgo</title>' || fail "home page"

# --- the settings of compose.yaml took effect ---------------------------------
docker inspect "$cid" >"$tmp/container.json"
jq -e --arg proxy "$proxy" '.[0]
	| .Config.User == "65532:65532"
	and .HostConfig.ReadonlyRootfs == true
	and .HostConfig.CapDrop == ["ALL"]
	and any(.HostConfig.SecurityOpt[]?; startswith("no-new-privileges"))
	and .HostConfig.RestartPolicy.Name == "unless-stopped"
	and .HostConfig.PortBindings["8087/tcp"][0].HostIp == "127.0.0.1"
	and (.Config.Env | index("SEEKGO_OUTBOUND_PROXY=" + $proxy) != null)' "$tmp/container.json" >/dev/null ||
	fail "the container does not have the settings of compose.yaml"
# compose.yaml has a health check of its own, because Podman does not always
# read one from an image. It must be the image's, except for start_interval,
# which compose.yaml leaves out (see the comment there). The image has a
# start interval and the container has none: the container runs compose.yaml's.
dc config --format json | jq -e '.services.seekgo.healthcheck.test == ["CMD", "/seekgo", "-healthcheck"]' >/dev/null ||
	fail "compose.yaml has no health check of its own"
docker image inspect "$img" | jq -cS '.[0].Config.Healthcheck | del(.StartInterval)' >"$tmp/hc-image"
jq -cS '.[0].Config.Healthcheck | del(.StartInterval)' "$tmp/container.json" >"$tmp/hc-container"
cat "$tmp/hc-image" "$tmp/hc-container"
cmp -s "$tmp/hc-image" "$tmp/hc-container" ||
	fail "the health check of compose.yaml differs from the image's in the command or the times"
docker image inspect "$img" | jq -e '(.[0].Config.Healthcheck.StartInterval // 0) > 0' >/dev/null ||
	fail "the image has no start interval, so this test cannot tell whose health check runs"
jq -e '(.[0].Config.Healthcheck.StartInterval // 0) == 0' "$tmp/container.json" >/dev/null ||
	fail "the container does not run the health check of compose.yaml"
# docker top wants a pid column in the ps format.
docker top "$cid" -eo pid,uid,args | grep -Eq '^ *[0-9]+ +65532 +/seekgo' || fail "/seekgo does not run as 65532"

# The binary carries its own CA roots, and the proxy was the closed port.
docker logs "$cid" >"$tmp/log" 2>&1 || true
grep -q 'seekgo started' "$tmp/log" || fail "no 'seekgo started' in the log"
grep -q 'listen=0.0.0.0:8087' "$tmp/log" || fail "not listening on 0.0.0.0:8087"
grep -q 'using the embedded fallback bundle' "$tmp/log" || fail "the embedded CA roots were not used"
i=0
until docker logs "$cid" 2>&1 | grep 'msg="engine handshake failed" engine=mojeek' | grep -q '127.0.0.1:9'; do
	i=$((i + 1))
	[ "$i" -lt 10 ] || fail "no failed handshake at the closed proxy in the log"
	sleep 1
done
if grep -q 'image cache off' "$tmp/log"; then
	fail "the image cache is off: the named volume is not writable"
fi

# The fresh named volume belongs to the image's user, and the app wrote to it.
vol=$(jq -r '.[0].Mounts[] | select(.Destination == "/var/cache/seekgo") | .Name' "$tmp/container.json")
test -n "$vol" || fail "no volume on /var/cache/seekgo"
out=$(docker run --rm -v "$vol:/c:ro" alpine sh -c \
	'stat -c "%u:%g %a" /c; find /c -mindepth 1 -maxdepth 1 -exec stat -c "%u:%g %n" {} +')
echo "$out"
echo "$out" | head -n 1 | grep -qx '65532:65532 750' || fail "the volume is not 65532:65532 0750"
echo "$out" | tail -n +2 | grep -q '^65532:65532 ' || fail "the app wrote nothing to the volume"

# --- a clean stop ------------------------------------------------------------
dc stop -t 15
code=$(docker inspect -f '{{.State.ExitCode}}' "$cid")
docker logs "$cid" 2>&1 | tail -n 5
test "$code" = 0 || fail "exit code $code after SIGTERM"
echo "image test passed"
