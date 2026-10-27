#!/usr/bin/env bash
set -euo pipefail

# TeamHarness OpenClaw adapter — skeleton (later phase).
#
# Idempotent by construction: the stub only checks the bundle layout and
# reports status. It installs nothing, so re-running it is always a no-op.

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BUNDLE_DIR="$(cd "${SCRIPT_DIR}/../.." && pwd)"
export AGENTTEAMS_BUNDLE_DIR="${AGENTTEAMS_BUNDLE_DIR:-$BUNDLE_DIR}"

if [ ! -f "${BUNDLE_DIR}/contract.yaml" ]; then
  echo "ERROR: bundle contract not found at ${BUNDLE_DIR}/contract.yaml" >&2
  exit 1
fi

echo "millforge-teamharness openclaw adapter: skeleton stub, nothing to install"
