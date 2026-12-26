#!/bin/bash
# Tests for storage-health-check.sh (read-only checks, stubbed mc/curl).

set -uo pipefail

PASS=0
FAIL=0
TMPDIR_ROOT=$(mktemp -d)
trap 'rm -rf "${TMPDIR_ROOT}"' EXIT

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
SCRIPT="${PROJECT_ROOT}/manager/scripts/init/storage-health-check.sh"

pass() { echo "  PASS: $1"; PASS=$((PASS + 1)); }
fail() { echo "  FAIL: $1"; echo "       expected: $2"; echo "       got:      $3"; FAIL=$((FAIL + 1)); }

BIN_DIR="${TMPDIR_ROOT}/bin"
mkdir -p "${BIN_DIR}"
cat > "${BIN_DIR}/mc" <<'STUB'
#!/bin/bash
# stub: alias set -> ok; admin info -> ok unless STUB_ADMIN_FAIL set;
# du -> size line; admin user list -> N lines.
case "$1" in
  alias) exit 0 ;;
  admin)
    if [ "$2" = "info" ]; then
      if [ -n "${STUB_ADMIN_FAIL:-}" ]; then exit 1; fi
      echo "Server: $3"; exit 0
    fi
    if [ "$2" = "user" ]; then
      for _ in $(seq 1 "${STUB_USER_COUNT:-3}"); do echo "user$RANDOM"; done
      exit 0
    fi
    if [ "$2" = "policy" ] && [ "$3" = "list" ]; then
      if [ "$4" = "health-dst" ] && [ -n "${STUB_POLICY_DRIFT:-}" ]; then
        printf 'worker-a\n'
      else
        printf 'worker-a\nworker-b\n'
      fi
      exit 0
    fi
    exit 0 ;;
  du) echo "1.5 GiB"; exit 0 ;;
esac
exit 0
STUB
cat > "${BIN_DIR}/curl" <<'STUB'
#!/bin/bash
if [ -n "${STUB_HEALTH_FAIL:-}" ]; then exit 1; fi
echo "ready"; exit 0
STUB
chmod +x "${BIN_DIR}/mc" "${BIN_DIR}/curl"
export PATH="${BIN_DIR}:${PATH}"

run_check() {
    SRC_ENDPOINT=http://src:9000 SRC_AK=ak SRC_SK=sk \
    DST_ENDPOINT=http://dst:9000 DST_AK=ak DST_SK=sk \
    SRC_BUCKET=agentteams-storage DST_BUCKET=agentteams-storage \
    bash "${SCRIPT}" "$@" 2>&1
}

out=$(run_check); rc=$?
if [ $rc -eq 0 ] && echo "$out" | grep -q 'all checks ok'; then pass "all checks ok"; else fail "all checks ok" "exit 0 + all checks ok" "rc=$rc out=$out"; fi

out=$(SRC_ENDPOINT= SRC_AK=ak SRC_SK=sk DST_ENDPOINT=http://dst:9000 DST_AK=ak DST_SK=sk bash "${SCRIPT}" 2>&1); rc=$?
if [ $rc -eq 4 ]; then pass "missing env exits 4"; else fail "missing env exits 4" "exit 4" "rc=$rc out=$out"; fi

out=$(run_check extra-arg 2>&1); rc=$?
if [ $rc -eq 4 ]; then pass "arguments rejected"; else fail "arguments rejected" "exit 4" "rc=$rc out=$out"; fi

export STUB_ADMIN_FAIL=1; out=$(run_check 2>&1); rc=$?; unset STUB_ADMIN_FAIL
if [ $rc -eq 2 ] && echo "$out" | grep -q 'RED'; then pass "admin info failure is red"; else fail "admin info failure is red" "exit 2 + RED" "rc=$rc out=$out"; fi

out=$(CAPACITY_BUDGET_BYTES=1610612736 CAPACITY_WARN_PCT=80 run_check 2>&1); rc=$?
if [ $rc -eq 0 ] && echo "$out" | grep -q 'WARN: source agentteams-storage capacity'; then pass "capacity watermark warns at budget"; else fail "capacity watermark warns" "exit 0 + WARN" "rc=$rc out=$out"; fi

out=$(CAPACITY_BUDGET_BYTES=2147483648 CAPACITY_WARN_PCT=80 run_check 2>&1); rc=$?
if [ $rc -eq 0 ] && ! echo "$out" | grep -q 'WARN: source'; then pass "below watermark stays quiet"; else fail "below watermark quiet" "exit 0, no WARN" "rc=$rc out=$out"; fi

out=$(STUB_POLICY_DRIFT=1 run_check 2>&1); rc=$?
if [ $rc -eq 0 ] && echo "$out" | grep -q 'IAM policy sets differ'; then pass "policy set drift warns (not red)"; else fail "policy set drift warns" "exit 0 + policy sets differ" "rc=$rc out=$out"; fi

echo
echo "storage-health-check tests: PASS=${PASS} FAIL=${FAIL}"
[ "${FAIL}" -eq 0 ]
