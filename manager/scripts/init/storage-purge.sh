#!/usr/bin/env bash
# storage-purge.sh — MinIO purge preflight gates (09 §四, step 2).
#
# This build implements the five preflight gates (G-1..G-5) and the
# --dry-run report. The execution phases (stop / archive / creds /
# cleanup / report) are NOT implemented here: a non-dry-run run that
# passes the gates exits 3 with an explicit message instead of
# touching anything destructive.
#
# Usage:
#   STATE_DIR=<dir> SRC_ENDPOINT=<url> SRC_AK=<ak> SRC_SK=<sk> \
#     SHADOW_DAYS=7 storage-purge.sh --dry-run
#   ... storage-purge.sh --yes          # gates only; execution refuses
#
# State file: $STATE_DIR/state.json with fields:
#   {"state": "VERIFIED"|"CUTOVER_DONE", "cutover_time": "<ISO8601>", ...}
#
# Exit codes: 0 ok · 1 general failure · 2 preflight gate red ·
#             3 execution not implemented · 4 usage · 130 interrupted.
set -uo pipefail

DRY_RUN=0
YES=0
for arg in "$@"; do
    case "$arg" in
        --dry-run) DRY_RUN=1 ;;
        --yes) YES=1 ;;
        -h|--help)
            echo "Usage: storage-purge.sh [--dry-run] [--yes]"; exit 0 ;;
        *) echo "storage-purge.sh: unknown argument: $arg" >&2; exit 4 ;;
    esac
done

STATE_DIR="${STATE_DIR:-}"
SHADOW_DAYS="${SHADOW_DAYS:-7}"
SRC_ENDPOINT="${SRC_ENDPOINT:-}"
SRC_AK="${SRC_AK:-}"
SRC_SK="${SRC_SK:-}"

fail_gate() { echo "storage-purge.sh: GATE RED [$1]: $2" >&2; exit 2; }

# --- G-1: state must be VERIFIED or CUTOVER_DONE -------------------------
if [ -z "$STATE_DIR" ]; then
    fail_gate "G-1" "STATE_DIR is not set (state file \$STATE_DIR/state.json required)"
fi
STATE_FILE="$STATE_DIR/state.json"
if [ ! -f "$STATE_FILE" ]; then
    fail_gate "G-1" "state file not found: $STATE_FILE"
fi
STATE="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1])).get("state",""))' "$STATE_FILE" 2>/dev/null || true)"
case "$STATE" in
    VERIFIED|CUTOVER_DONE) ;;
    *) fail_gate "G-1" "state=$STATE (expected VERIFIED or CUTOVER_DONE)" ;;
esac
echo "G-1 PASS: state=$STATE"

# --- G-2: shadow period elapsed -------------------------------------------
CUTOVER_TIME="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1])).get("cutover_time",""))' "$STATE_FILE" 2>/dev/null || true)"
if [ -z "$CUTOVER_TIME" ]; then
    fail_gate "G-2" "cutover_time missing in $STATE_FILE"
fi
ELAPSED_DAYS="$(python3 -c '
import sys, datetime
cut = datetime.datetime.fromisoformat(sys.argv[1].replace("Z", "+00:00"))
now = datetime.datetime.now(datetime.timezone.utc)
print(int((now - cut).total_seconds() // 86400))
' "$CUTOVER_TIME" 2>/dev/null || echo 0)"
if [ "$ELAPSED_DAYS" -lt "$SHADOW_DAYS" ]; then
    fail_gate "G-2" "shadow period not elapsed: ${ELAPSED_DAYS}d < SHADOW_DAYS=${SHADOW_DAYS}d (cutover_time=$CUTOVER_TIME)"
fi
echo "G-2 PASS: shadow period elapsed (${ELAPSED_DAYS}d >= ${SHADOW_DAYS}d)"

# --- G-3: source silence ---------------------------------------------------
# Write silence: newest object mtime on the source must be >= 1h old.
# Connection silence: host `ss` on :9000 for 10 minutes = 0 (only when
# `ss` is available; otherwise report as unverified, per 09 §4.1).
if ! command -v mc >/dev/null 2>&1; then
    fail_gate "G-3" "mc not found on PATH (required for source-silence check)"
fi
if [ -z "$SRC_ENDPOINT" ] || [ -z "$SRC_AK" ] || [ -z "$SRC_SK" ]; then
    fail_gate "G-3" "SRC_ENDPOINT/SRC_AK/SRC_SK required for source-silence check"
fi
mc alias set purge-src "$SRC_ENDPOINT" "$SRC_AK" "$SRC_SK" >/dev/null 2>&1 \
    || fail_gate "G-3" "mc alias set purge-src failed"
NEWEST="$(mc ls --recursive --json "purge-src/$(echo "${SRC_BUCKET:-agentteams-storage}" | cut -d/ -f1)" 2>/dev/null \
    | python3 -c 'import sys, json; print(max((json.loads(l).get("lastModified","") for l in sys.stdin if l.strip()), default=""))' 2>/dev/null || true)"
if [ -z "$NEWEST" ]; then
    fail_gate "G-3" "could not determine newest source object mtime"
fi
AGE_MIN="$(python3 -c '
import sys, datetime
ts = datetime.datetime.fromisoformat(sys.argv[1].replace("Z", "+00:00"))
print(int((datetime.datetime.now(datetime.timezone.utc) - ts).total_seconds() // 60))
' "$NEWEST" 2>/dev/null || echo 0)"
if [ "$AGE_MIN" -lt 60 ]; then
    fail_gate "G-3" "write silence: newest source object is ${AGE_MIN}m old (< 60m)"
fi
if command -v ss >/dev/null 2>&1; then
    CONN_COUNT="$(ss -tn state established '(dport = :9000 or sport = :9000)' 2>/dev/null | grep -c . || true)"
    if [ "$CONN_COUNT" -gt 0 ]; then
        fail_gate "G-3" "connection silence: ${CONN_COUNT} established connection(s) on :9000"
    fi
    echo "G-3 PASS: write silence ${AGE_MIN}m; connection silence verified (0 established on :9000)"
else
    echo "G-3 PASS (write silence ${AGE_MIN}m; connection silence UNVERIFIED: ss not found)"
fi

# --- G-4: dual confirmation ------------------------------------------------
if [ "$DRY_RUN" -eq 1 ]; then
    echo "G-4 (dry-run): confirmation not required; execution is not attempted"
elif [ "$YES" -eq 1 ]; then
    echo "G-4 PASS: --yes supplied by operator (Manager path: explicit confirmation)"
else
    printf "Type MIGRATE_OK to confirm MinIO purge: "
    read -r CONFIRM || exit 130
    if [ "$CONFIRM" != "MIGRATE_OK" ]; then
        fail_gate "G-4" "confirmation input was not MIGRATE_OK"
    fi
    echo "G-4 PASS: interactive confirmation MIGRATE_OK"
fi

# --- G-5: snapshot confirmation --------------------------------------------
if [ "$DRY_RUN" -eq 1 ]; then
    echo "G-5 (dry-run): snapshot confirmation not required"
elif [ -n "${SNAPSHOT_NAMES:-}" ]; then
    echo "G-5: snapshots reported: $SNAPSHOT_NAMES"
    if [ "$YES" -ne 1 ]; then
        printf "Confirm snapshots are taken (type SNAPSHOT_OK): "
        read -r SNAP_CONFIRM || exit 130
        if [ "$SNAP_CONFIRM" != "SNAPSHOT_OK" ]; then
            fail_gate "G-5" "snapshot confirmation was not SNAPSHOT_OK"
        fi
    fi
    echo "G-5 PASS: snapshot confirmation"
else
    echo "G-5 WARN: no SNAPSHOT_NAMES given; recommend taking a snapshot before purge (generic profile)"
fi

if [ "$DRY_RUN" -eq 1 ]; then
    echo "storage-purge.sh: DRY RUN — all gates passed; no destructive action taken"
    exit 0
fi

echo "storage-purge.sh: all gates passed, but execution phases (stop/archive/creds/cleanup/report) are not implemented in this build" >&2
exit 3
