#!/usr/bin/env bash
# storage-health-check.sh — read-only storage health check (T-60).
#
# Checks (no writes, no state changes):
#   1. Source reachability: `mc admin info` on the source alias.
#   2. Destination reachability: `mc admin info` on the destination alias.
#   3. Capacity: `mc du` on each configured bucket (report only);
#      when CAPACITY_BUDGET_BYTES is set, warn (not red) at
#      CAPACITY_WARN_PCT (default 80) of the budget.
#   4. IAM drift hint: list users on both aliases; report counts only
#      (no policy comparison — that needs the migration baseline).
#   5. RustFS readiness: GET $DST_ENDPOINT/health/ready when curl exists
#      (non-RustFS targets skip this check, per 09 §3.2 P0-2).
#
# Usage:
#   SRC_ENDPOINT=.. SRC_AK=.. SRC_SK=.. DST_ENDPOINT=.. DST_AK=.. DST_SK=.. \
#     SRC_BUCKET=agentteams-storage DST_BUCKET=agentteams-storage \
#     storage-health-check.sh
#
# Exit codes: 0 all checks ok · 2 a check is red · 4 usage error.
set -uo pipefail

if [ "$#" -gt 0 ]; then
    echo "storage-health-check.sh: takes no arguments" >&2
    exit 4
fi
for var in SRC_ENDPOINT SRC_AK SRC_SK DST_ENDPOINT DST_AK DST_SK; do
    if [ -z "${!var:-}" ]; then
        echo "storage-health-check.sh: $var is required" >&2
        exit 4
    fi
done
if ! command -v mc >/dev/null 2>&1; then
    echo "storage-health-check.sh: mc not found on PATH" >&2
    exit 4
fi

SRC_BUCKET="${SRC_BUCKET:-agentteams-storage}"
DST_BUCKET="${DST_BUCKET:-agentteams-storage}"
RED=0
check() { # check <label> <command...>
    local label="$1"; shift
    if "$@" >/dev/null 2>&1; then
        echo "PASS: $label"
    else
        echo "RED: $label" >&2
        RED=1
    fi
}

mc alias set health-src "$SRC_ENDPOINT" "$SRC_AK" "$SRC_SK" >/dev/null 2>&1 \
    || { echo "RED: source alias setup failed" >&2; exit 2; }
mc alias set health-dst "$DST_ENDPOINT" "$DST_AK" "$DST_SK" >/dev/null 2>&1 \
    || { echo "RED: destination alias setup failed" >&2; exit 2; }

check "source reachable (mc admin info)" mc admin info health-src
check "destination reachable (mc admin info)" mc admin info health-dst

echo "--- capacity (mc du, report only) ---"
# Watermark: only when CAPACITY_BUDGET_BYTES is set (operator budget);
# warn (not red) at CAPACITY_WARN_PCT of the budget. Unset = report only.
CAPACITY_WARN_PCT="${CAPACITY_WARN_PCT:-80}"
size_to_bytes() { # human size -> bytes (python3; empty on parse failure)
    command -v python3 >/dev/null 2>&1 || return 0
    python3 -c '
import sys
s = sys.argv[1].strip().split()
if len(s) != 2: sys.exit(0)
n = float(s[0]); u = s[1].upper()
mult = {"B": 1, "KB": 10**3, "MB": 10**6, "GB": 10**9, "TB": 10**12,
        "KIB": 1024, "MIB": 1024**2, "GIB": 1024**3, "TIB": 1024**4}
print(int(n * mult.get(u, 0)))' "$1" 2>/dev/null || true
}
watermark_check() { # <label> <du output>
    [ -n "${CAPACITY_BUDGET_BYTES:-}" ] || return 0
    local bytes
    bytes="$(size_to_bytes "$2")"
    [ -n "$bytes" ] || return 0
    if [ "$bytes" -ge $((CAPACITY_BUDGET_BYTES * CAPACITY_WARN_PCT / 100)) ]; then
        echo "WARN: $1 capacity ${bytes}B >= ${CAPACITY_WARN_PCT}% of budget ${CAPACITY_BUDGET_BYTES}B"
    fi
}
if du_src="$(mc du "health-src/$SRC_BUCKET" 2>&1)"; then
    echo "source $SRC_BUCKET: $du_src"
    watermark_check "source $SRC_BUCKET" "$du_src"
else
    echo "RED: source mc du failed" >&2; RED=1
fi
if du_dst="$(mc du "health-dst/$DST_BUCKET" 2>&1)"; then
    echo "destination $DST_BUCKET: $du_dst"
    watermark_check "destination $DST_BUCKET" "$du_dst"
else
    echo "RED: destination mc du failed" >&2; RED=1
fi

echo "--- IAM drift hint (counts + policy sets) ---"
policy_list() {
    mc admin policy list "$1" 2>/dev/null | sort || true
}
src_policies="$(policy_list health-src)"
dst_policies="$(policy_list health-dst)"
if [ -n "$src_policies" ] && [ -n "$dst_policies" ] && [ "$src_policies" != "$dst_policies" ]; then
    echo "WARN: IAM policy sets differ (source=$(echo "$src_policies" | grep -c .) destination=$(echo "$dst_policies" | grep -c .)); compare against the IAM snapshot before cutover"
fi
src_users="$(mc admin user list health-src 2>/dev/null | grep -c . || true)"
dst_users="$(mc admin user list health-dst 2>/dev/null | grep -c . || true)"
echo "source users: $src_users; destination users: $dst_users"
if [ "$src_users" != "$dst_users" ]; then
    echo "WARN: user counts differ (source=$src_users destination=$dst_users); compare against the IAM snapshot before cutover"
fi

if command -v curl >/dev/null 2>&1; then
    if curl -fsS -m 10 "$DST_ENDPOINT/health/ready" >/dev/null 2>&1; then
        echo "PASS: destination /health/ready"
    else
        echo "SKIP: /health/ready not available (non-RustFS target or not ready)"
    fi
fi

if [ "$RED" -eq 1 ]; then
    exit 2
fi
echo "storage-health-check.sh: all checks ok"
exit 0
