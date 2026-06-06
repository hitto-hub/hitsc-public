#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_DIR="${HITSC_REPO_DIR:-$(cd "${SCRIPT_DIR}/.." && pwd)}"
DATA_DIR="${HITSC_DATA_DIR:-/var/lib/hitsc-firecracker}"
PROBLEM_ID="${1:-smoke-001}"
SNAPSHOT_ID="${SNAPSHOT_ID:-snap-identity-${PROBLEM_ID}-$(date -u +%Y%m%d-%H%M%S)}"
HITSC_BIN="${HITSC_BIN:-${REPO_DIR}/hitsc}"
KEEP_ARTIFACTS="${KEEP_HITSC_IDENTITY_TEST_ARTIFACTS:-0}"

require_root() {
  if [[ "${EUID}" -ne 0 ]]; then
    echo "run as root: sudo $0 [problem-id]" >&2
    echo "This test creates Firecracker microVMs, TAP devices, and network namespaces." >&2
    exit 1
  fi
}

require_cmd() {
  local name="$1"
  if ! command -v "${name}" >/dev/null 2>&1; then
    echo "missing command: ${name}" >&2
    exit 1
  fi
}

require_hitsc_bin() {
  if [[ ! -x "${HITSC_BIN}" ]]; then
    echo "HITSC_BIN is not executable: ${HITSC_BIN}" >&2
    echo "Build first: go build -o ./hitsc ./cmd/hitsc" >&2
    exit 1
  fi
}

run_hitsc() {
  HITSC_DATA_DIR="${DATA_DIR}" "${HITSC_BIN}" "$@"
}

issue_ticket() {
  local output ticket_id
  output="$(run_hitsc ticket issue "${PROBLEM_ID}")"
  printf '%s\n' "${output}" >&2
  ticket_id="$(awk -F'"' '/"id":/ { print $4; exit }' <<<"${output}")"
  if [[ -z "${ticket_id}" ]]; then
    echo "failed to parse ticket id" >&2
    exit 1
  fi
  printf '%s\n' "${ticket_id}"
}

identity_paths_for_ticket() {
  local ticket_id="$1"
  local base="${DATA_DIR}/instances/${ticket_id}"
  if [[ -f "${base}/identity.ext4" ]]; then
    printf '%s\n' "${base}/identity.ext4"
  fi
  if [[ -d "${base}/nodes" ]]; then
    find "${base}/nodes" -mindepth 2 -maxdepth 2 -type f -name identity.ext4 | sort
  fi
}

assert_identity_env() {
  local ticket_id="$1"
  local found=0
  local path env
  while IFS= read -r path; do
    [[ -n "${path}" ]] || continue
    found=1
    echo "== identity.env: ${path}"
    env="$(debugfs -R 'cat /identity.env' "${path}" 2>/dev/null)"
    printf '%s\n' "${env}"
    grep -q "^HITSC_TICKET_ID=${ticket_id}$" <<<"${env}"
    grep -q "^HITSC_PROBLEM_ID=${PROBLEM_ID}$" <<<"${env}"
    grep -q '^HITSC_INSTANCE_ID=' <<<"${env}"
    grep -q '^HITSC_HOSTNAME=' <<<"${env}"
  done < <(identity_paths_for_ticket "${ticket_id}")

  if [[ "${found}" -ne 1 ]]; then
    echo "identity.ext4 was not created for ticket ${ticket_id}" >&2
    exit 1
  fi
}

cleanup_ticket() {
  local ticket_id="${1:-}"
  [[ -n "${ticket_id}" ]] || return 0
  if [[ "${KEEP_ARTIFACTS}" == "1" ]]; then
    echo "keeping ticket artifacts: ${ticket_id}" >&2
    return 0
  fi
  run_hitsc ticket destroy "${ticket_id}" >/dev/null 2>&1 || true
}

require_root
require_cmd debugfs
require_cmd mkfs.ext4
require_hitsc_bin

cd "${REPO_DIR}"

ticket_id=""
trap 'cleanup_ticket "${ticket_id}"' EXIT

echo "== prepare snapshot"
echo "problem=${PROBLEM_ID}"
echo "snapshot=${SNAPSHOT_ID}"
run_hitsc snapshot prepare "${PROBLEM_ID}" --id "${SNAPSHOT_ID}" --timeout 60

echo "== verify snapshot metadata"
run_hitsc snapshot show "${PROBLEM_ID}" "${SNAPSHOT_ID}" | grep -q '"identity_drive_path"'
run_hitsc snapshot show "${PROBLEM_ID}" "${SNAPSHOT_ID}" | grep -q '"identity_drive_path_on_host"'

echo "== issue ticket"
ticket_id="$(issue_ticket)"

echo "== start ticket from snapshot"
HITSC_DATA_DIR="${DATA_DIR}" \
HITSC_RUNTIME_BACKEND=snapshot-restore \
HITSC_SNAPSHOT_ID="${SNAPSHOT_ID}" \
  "${HITSC_BIN}" ticket start "${ticket_id}"

echo "== verify identity drive"
assert_identity_env "${ticket_id}"

echo "PASS: identity drive snapshot restore test passed"
echo "ticket=${ticket_id}"
echo "snapshot=${SNAPSHOT_ID}"
