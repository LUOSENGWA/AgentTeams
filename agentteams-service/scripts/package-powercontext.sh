#!/usr/bin/env bash
# Build a PowerContext wheel and write its bundle manifest (sha256 + size).
# The kernel verifies the manifest before installing/updating the module.
#
# usage: package-powercontext.sh <pc-src-dir> <out-dir>
set -euo pipefail

SRC="$1"
OUT="$2"
if [ -z "$SRC" ] || [ -z "$OUT" ]; then
  echo "usage: package-powercontext.sh <pc-src-dir> <out-dir>" >&2
  exit 2
fi
mkdir -p "$OUT"
cd "$SRC"

if python3 -m build --version >/dev/null 2>&1; then
  python3 -m build --wheel --outdir "$OUT" >/dev/null
else
  python3 -m pip wheel --no-deps -w "$OUT" . >/dev/null
fi

WHEEL=$(ls -t "$OUT"/powercontext-*.whl | head -1)
VERSION=$(basename "$WHEEL" | sed -E 's/^powercontext-([^-]+)-.*$/\1/')
SHA=$(sha256sum "$WHEEL" | awk '{print $1}')
SIZE=$(stat -c %s "$WHEEL")
GIT=$(git rev-parse HEAD 2>/dev/null || echo unknown)
BUILT=$(date -u +%Y-%m-%dT%H:%M:%SZ)
NAME=$(basename "$WHEEL")

jq -n \
  --arg m powercontext \
  --arg v "$VERSION" \
  --arg c alpha \
  --arg g "$GIT" \
  --arg b "$BUILT" \
  --arg n "$NAME" \
  --arg s "$SHA" \
  --argjson z "$SIZE" \
  --argjson proto 1 \
  '{
    module:$m, version:$v, channel:$c, git_commit:$g, built_at:$b,
    protocol:$proto,
    platforms:["linux/amd64","linux/arm64"],
    runtime:{type:"python-venv", entrypoint:["venv/bin/python","-m","powercontext_module"], args:["--socket","{socket}"]},
    requires:{"agentteams-service":">=0.1.0 <1.0.0", database:"oceanbase", schema:"mem"},
    migrations:{command:["venv/bin/python","-m","powercontext_module.migrate"], dir:"migrations"},
    health:{path:"/healthz", ready:"/readyz", timeout_seconds:30},
    capabilities:["scope","atomic-memory","topic-memory","retrieval","handoff"],
    routes:["/internal/v1/mem/*"],
    files:[{name:$n,sha256:$s,size:$z}]
  }' \
  > "$OUT/powercontext-bundle.json"

echo "wheel: $(basename "$WHEEL")"
echo "version: $VERSION"
echo "sha256: $SHA"
echo "manifest: $OUT/powercontext-bundle.json"
