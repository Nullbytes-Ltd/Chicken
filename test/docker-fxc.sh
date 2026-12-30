#!/usr/bin/env bash
# Two Linux containers test transport and lifetime only. No Windows runner,
# real project, SDK, signing key or external network is involved.
set -euo pipefail
cd "$(dirname "$0")/.."
umask 077
tmp=$(mktemp -d)
name="chicken-fxc-${tmp##*.}"
name=${name,,}
cleanup() {
  docker rm -f "$name-worker" "$name-initiator" >/dev/null 2>&1 || true
  docker network rm "$name" >/dev/null 2>&1 || true
  docker image rm "$name" >/dev/null 2>&1 || true
  rm -rf -- "$tmp"
}
trap cleanup EXIT
mkdir "$tmp/bin"
CGO_ENABLED=0 GOOS=linux go test -c -trimpath -o "$tmp/bin/session" ./cmd/chicken
chmod 555 "$tmp/bin/session"
docker build --network none -t "$name" "$tmp/bin" -f - <<'EOF'
FROM scratch
COPY session /session
USER 65532:65532
ENTRYPOINT ["/session", "-test.v", "-test.timeout=45s", "-test.run=^TestFXCDockerTransport$"]
EOF
docker network create --internal "$name" >/dev/null
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 1 \
  -subj /CN=chicken-disposable -keyout "$tmp/ca.key" -out "$tmp/ca.pem"
for role in worker initiator; do
  dir="$tmp/$role"
  mkdir "$dir"
  cp "$tmp/ca.pem" "$dir/"
  openssl req -new -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes \
    -subj "/CN=$role" -keyout "$dir/key.pem" -out "$tmp/$role.csr"
  usage=clientAuth
  if [[ $role == worker ]]; then usage=serverAuth; fi
  printf 'subjectAltName=DNS:%s\nextendedKeyUsage=%s\n' "$role" "$usage" >"$tmp/ext"
  openssl x509 -req -in "$tmp/$role.csr" -CA "$tmp/ca.pem" -CAkey "$tmp/ca.key" \
    -CAcreateserial -days 1 -extfile "$tmp/ext" -out "$dir/cert.pem"
  # Private parent on the host. Each container sees only its own test files.
  chmod 755 "$dir"
  chmod 444 "$dir"/*.pem
done
run_role() {
  local role=$1
  shift
  docker run --name "$name-$role" --network "$name" --network-alias "$role" \
    --read-only --cap-drop ALL --security-opt no-new-privileges --pids-limit 32 \
    --cpus 0.5 --memory 128m --memory-swap 128m -e GOMAXPROCS=2 \
    -e "CHICKEN_DOCKER_ROLE=$role" --mount "type=bind,src=$tmp/$role,dst=/tls,readonly" \
    "$@" "$name"
}
run_role worker --detach >/dev/null
run_role initiator
status=$(docker wait "$name-worker")
docker logs "$name-worker"
test "$status" = 0
for role in worker initiator; do
  docker logs "$name-$role" 2>&1 | grep '^--- PASS: TestFXCDockerTransport '
done
