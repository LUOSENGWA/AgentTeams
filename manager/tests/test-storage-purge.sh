#!/bin/bash
# Tests for storage-purge.sh preflight gates (09 §四 G-1..G-5).
# Stubs `mc` and `ss` on PATH; never touches a real backend.

set -uo pipefail

PASS=0
FAIL=0
TMPDIR_ROOT=$(mktemp -d)
trap 'rm -rf "${TMPDIR_ROOT}"' EXIT

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
SCRIPT="${PROJECT_ROOT}/manager/scripts/init/storage-purge.sh"

pass() { echo "  PASS: $1"; PASS=$((PASS + 1)); }
fail() { echo "  FAIL: $1"; echo "       expected: $2"; echo "       got:      $3"; FAIL=$((FAIL + 1)); }

# --- stub mc / ss -----------------------------------------------------------
BIN_DIR="${TMPDIR_ROOT}/bin"
mkdir -p "${BIN_DIR}"
cat > "${BIN_DIR}/mc" <<'STUB'
#!/bin/bash
# stub: alias set -> ok; ls --recursive --json -> one object with $STUB_MTIME
if [ "$1" = "alias" ]; then exit 0; fi
if [ "$1" = "ls" ]; then
    printf '{"lastModified":"%s"}\n' "${STUB_MTIME:-2026-12-18T00:00:00Z}"
    exit 0
fi
exit 0
STUB
cat > "${BIN_DIR}/ss" <<'STUB'
#!/bin/bash
# stub: report ${STUB_CONN_COUNT:-0} established lines on :9000
for _ in $(seq 1 "${STUB_CONN_COUNT:-0}"); do
    echo "ESTAB 0 0 10.0.0.1:9000 10.0.0.2:50000"
done
exit 0
STUB
chmod +x "${BIN_DIR}/mc" "${BIN_DIR}/ss"
export PATH="${BIN_DIR}:${PATH}"

write_state() {
    local dir="$1" state="$2" cutover="$3"
    mkdir -p "${dir}"
    cat > "${dir}/state.json" <<EOF
{"state": "${state}", "cutover_time": "${cutover}"}
EOF
}

run_purge() {
    local dir="$1"; shift
    STATE_DIR="${dir}" SRC_ENDPOINT=http://src:9000 SRC_AK=ak SRC_SK=sk \
        SHADOW_DAYS=7 bash "${SCRIPT}" "$@" 2>&1
}

# Time fixtures must be relative to now: fixed timestamps age past the
# shadow-period / write-silence gates and turn into false passes/fails.
iso_ago_days() {
    python3 -c 'import sys, datetime; print((datetime.datetime.now(datetime.timezone.utc) - datetime.timedelta(days=int(sys.argv[1]))).strftime("%Y-%m-%dT%H:%M:%SZ"))' "$1"
}
iso_ago_minutes() {
    python3 -c 'import sys, datetime; print((datetime.datetime.now(datetime.timezone.utc) - datetime.timedelta(minutes=int(sys.argv[1]))).strftime("%Y-%m-%dT%H:%M:%SZ"))' "$1"
}

# --- G-1: bad state ---------------------------------------------------------
D="${TMPDIR_ROOT}/case1"; write_state "${D}" "CONVERGING" "2026-12-18T00:00:00Z"
out=$(run_purge "${D}" --dry-run 2>&1); rc=$?
if [ $rc -eq 2 ] && echo "$out" | grep -q 'G-1'; then pass "G-1 rejects non-terminal state"; else fail "G-1 rejects non-terminal state" "exit 2 + G-1" "rc=$rc out=$out"; fi

D="${TMPDIR_ROOT}/case2"; write_state "${D}" "VERIFIED" "$(iso_ago_days 8)"
out=$(run_purge "${D}" --dry-run 2>&1); rc=$?
if [ $rc -eq 0 ] && echo "$out" | grep -q 'DRY RUN'; then pass "dry-run passes all gates"; else fail "dry-run passes all gates" "exit 0 + DRY RUN" "rc=$rc out=$out"; fi

D="${TMPDIR_ROOT}/case3"; write_state "${D}" "VERIFIED" "$(iso_ago_days 1)"
out=$(run_purge "${D}" --dry-run 2>&1); rc=$?
if [ $rc -eq 2 ] && echo "$out" | grep -q 'G-2'; then pass "G-2 rejects short shadow period"; else fail "G-2 rejects short shadow period" "exit 2 + G-2" "rc=$rc out=$out"; fi

D="${TMPDIR_ROOT}/case4"; write_state "${D}" "VERIFIED" "$(iso_ago_days 8)"
export STUB_MTIME="$(iso_ago_minutes 10)"; out=$(run_purge "${D}" --dry-run 2>&1); rc=$?; unset STUB_MTIME
if [ $rc -eq 2 ] && echo "$out" | grep -q 'G-3'; then pass "G-3 rejects recent write"; else fail "G-3 rejects recent write" "exit 2 + G-3" "rc=$rc out=$out"; fi

D="${TMPDIR_ROOT}/case5"; write_state "${D}" "VERIFIED" "$(iso_ago_days 8)"
export STUB_CONN_COUNT=2; out=$(run_purge "${D}" --dry-run 2>&1); rc=$?; unset STUB_CONN_COUNT
if [ $rc -eq 2 ] && echo "$out" | grep -q 'G-3'; then pass "G-3 rejects live connections"; else fail "G-3 rejects live connections" "exit 2 + G-3" "rc=$rc out=$out"; fi

D="${TMPDIR_ROOT}/case6"; write_state "${D}" "VERIFIED" "$(iso_ago_days 8)"
out=$(run_purge "${D}" 2>&1 <<< "NOPE"); rc=$?
if [ $rc -eq 2 ] && echo "$out" | grep -q 'G-4'; then pass "G-4 rejects wrong confirmation"; else fail "G-4 rejects wrong confirmation" "exit 2 + G-4" "rc=$rc out=$out"; fi

D="${TMPDIR_ROOT}/case7"; write_state "${D}" "VERIFIED" "$(iso_ago_days 8)"
out=$(run_purge "${D}" --yes 2>&1); rc=$?
if [ $rc -eq 3 ] && echo "$out" | grep -q 'not implemented'; then pass "execution phases refuse explicitly (exit 3)"; else fail "execution phases refuse explicitly" "exit 3 + not implemented" "rc=$rc out=$out"; fi

echo
echo "storage-purge tests: PASS=${PASS} FAIL=${FAIL}"
[ "${FAIL}" -eq 0 ]
