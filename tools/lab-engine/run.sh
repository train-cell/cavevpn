#!/bin/sh
# Runs a command in the agent test container: no network, the source read-only.
# Usage: tools/lab-engine/run.sh go test -race ./internal/engine/...
set -eu
here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../.." && pwd)
image=cveng-go:dev
docker image inspect "$image" >/dev/null 2>&1 || docker build -q -t "$image" "$here" >/dev/null
modcache=$(go env GOMODCACHE)
exec docker run --rm --network none --cap-add SYS_PTRACE --cap-add NET_ADMIN -e CAVEVPN_LAB=1 -e CAVEVPN_BENCH --name "cveng-run-$$" \
  -v "$root:/src:ro" -v "$modcache:/go/pkg/mod:ro" -v cveng-gocache:/root/.cache/go-build \
  --tmpfs /tmp:exec "$image" "$@"
