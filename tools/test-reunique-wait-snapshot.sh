#!/usr/bin/env bash
# snapshot-reunique PoCの検証
set -euo pipefail

PROBLEM_ID="${1:-smoke-001}"
REPO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DATA_DIR="${HITSC_DATA_DIR:-/var/lib/hitsc-firecracker}"
REUNIQUE_ROOTFS="${REUNIQUE_ROOTFS:-${DATA_DIR}/rootfs/ubuntu-24.04-reunique-base.ext4}"
SNAPSHOT_ID="${SNAPSHOT_ID:-snap-reunique-${PROBLEM_ID}-$(date -u +%Y%m%d-%H%M%S)}"
KEEP_TICKET="${KEEP_TICKET:-0}"
KEEP_SNAPSHOT="${KEEP_SNAPSHOT:-1}"
KEEP_PROBLEM_ROOTFS="${KEEP_PROBLEM_ROOTFS:-0}"
RESTORE_TIMEOUT="${RESTORE_TIMEOUT:-90}"
HITSC_BIN="${HITSC_BIN:-}"
REUNIQUE_ROOTFS_FALLBACK=0

if [[ "${EUID}" -ne 0 ]]; then
  echo "run as root: sudo $0 ${PROBLEM_ID}" >&2
  exit 1
fi

if ! command -v python3 >/dev/null 2>&1; then
  echo "missing command: python3" >&2
  exit 1
fi

if [[ -z "${HITSC_BIN}" ]]; then
  if [[ -x "${REPO_DIR}/hitsc" ]]; then
    HITSC_BIN="${REPO_DIR}/hitsc"
  else
    HITSC_BIN="$(command -v hitsc || true)"
  fi
fi

if [[ -z "${HITSC_BIN}" || ! -x "${HITSC_BIN}" ]]; then
  cat >&2 <<EOF
missing hitsc binary

Build one first:
  go build -o ${REPO_DIR}/hitsc ./cmd/hitsc
EOF
  exit 1
fi

PROBLEM_DIR="${DATA_DIR}/problems/${PROBLEM_ID}"
TICKET_ID=""
ROOTFS_NAMES=()
ROOTFS_PATHS=()
ROOTFS_BACKUPS=()
ROOTFS_HAD=()
MOUNT_DIRS=()

run_hitsc() {
  "${HITSC_BIN}" --data-dir "${DATA_DIR}" "$@"
}

log_contains() {
  local dir="$1"
  local marker="$2"
  local file
  while IFS= read -r file; do
    if grep -q "${marker}" "${file}"; then
      return 0
    fi
  done < <(find "${dir}" -type f \( -name stdout.log -o -name stderr.log \))
  return 1
}

tail_logs() {
  local dir="$1"
  local file
  while IFS= read -r file; do
    echo "== ${file}"
    tail -n 80 "${file}" || true
  done < <(find "${dir}" -type f \( -name stdout.log -o -name stderr.log \) | sort)
}

wait_log_contains() {
  local dir="$1"
  local marker="$2"
  local timeout="$3"
  local start="${SECONDS}"
  while (( SECONDS - start < timeout )); do
    if log_contains "${dir}" "${marker}"; then
      return 0
    fi
    sleep 1
  done
  return 1
}

wait_ticket_running() {
  local ticket_id="$1"
  local timeout="$2"
  local start="${SECONDS}"
  local status_file
  status_file="$(mktemp)"
  while (( SECONDS - start < timeout )); do
    if run_hitsc ticket status "${ticket_id}" >"${status_file}" 2>/dev/null &&
      python3 - "${status_file}" <<'PY'; then
import json
import sys

with open(sys.argv[1], encoding="utf-8") as f:
    data = json.load(f)

instances = data.get("instances")
if not instances and data.get("instance"):
    instances = [data["instance"]]
if not instances:
    raise SystemExit(1)
if all(instance.get("status") == "RUNNING" for instance in instances):
    raise SystemExit(0)
raise SystemExit(1)
PY
      rm -f "${status_file}"
      return 0
    fi
    sleep 1
  done
  echo "ticket did not become RUNNING within ${timeout}s" >&2
  cat "${status_file}" >&2 || true
  rm -f "${status_file}"
  return 1
}

problem_rootfs_templates() {
  local problem_json
  problem_json="$(mktemp)"
  run_hitsc problem show "${PROBLEM_ID}" >"${problem_json}"
  python3 - "${problem_json}" <<'PY'
import json
import sys

with open(sys.argv[1], encoding="utf-8") as f:
    problem = json.load(f)

nodes = problem.get("topology", {}).get("nodes") or []
if nodes:
    for node in nodes:
        print(f"{node['name']}\t{node['image']['rootfs_template']}")
else:
    print(f"default\t{problem['image']['rootfs_template']}")
PY
  rm -f "${problem_json}"
}

require_under_problem_dir() {
  local path="$1"
  local real_problem
  local real_path
  real_problem="$(realpath -m "${PROBLEM_DIR}")"
  real_path="$(realpath -m "${path}")"
  case "${real_path}" in
    "${real_problem}"/*) ;;
    *)
      echo "refusing to modify rootfs outside problem dir: ${path}" >&2
      exit 1
      ;;
  esac
}

copy_reflink_auto() {
  local src="$1"
  local dst="$2"
  cp --reflink=auto "${src}" "${dst}" 2>/dev/null || cp "${src}" "${dst}"
}

install_reunique_wait_into_rootfs() {
  local rootfs="$1"
  local mount_dir
  mount_dir="$(mktemp -d)"
  MOUNT_DIRS+=("${mount_dir}")
  mount -o loop "${rootfs}" "${mount_dir}"
  HITSC_REPO_DIR="${REPO_DIR}" "${REPO_DIR}/tools/install-reunique-wait-rootfs.sh" "${mount_dir}" >/dev/null
  sync
  umount -R "${mount_dir}"
  rmdir "${mount_dir}" || true
}

prepare_rootfs_templates() {
  local stamp
  local name
  local path
  local backup
  stamp="$(date -u +%Y%m%d-%H%M%S)"

  while IFS=$'\t' read -r name path; do
    if [[ -z "${name}" || -z "${path}" ]]; then
      continue
    fi
    require_under_problem_dir "${path}"
    ROOTFS_NAMES+=("${name}")
    ROOTFS_PATHS+=("${path}")
    backup="${path}.pre-reunique-test.${stamp}"
    ROOTFS_BACKUPS+=("${backup}")
    if [[ -f "${path}" ]]; then
      ROOTFS_HAD+=("1")
      mv "${path}" "${backup}"
      copy_reflink_auto "${backup}" "${path}"
    else
      ROOTFS_HAD+=("0")
      if [[ ! -f "${REUNIQUE_ROOTFS}" ]]; then
        cat >&2 <<EOF
missing rootfs template: ${path}
missing fallback reunique rootfs: ${REUNIQUE_ROOTFS}

Build the fallback first:
  sudo OUTPUT=${REUNIQUE_ROOTFS} ENABLE_REUNIQUE_WAIT=1 ${REPO_DIR}/tools/build-ubuntu-24.04-rootfs.sh
EOF
        exit 1
      fi
      REUNIQUE_ROOTFS_FALLBACK=1
      copy_reflink_auto "${REUNIQUE_ROOTFS}" "${path}"
    fi
    echo "install reunique wait: node=${name} rootfs=${path}"
    install_reunique_wait_into_rootfs "${path}"
  done < <(problem_rootfs_templates)

  if [[ "${#ROOTFS_PATHS[@]}" -eq 0 ]]; then
    echo "no rootfs templates found for ${PROBLEM_ID}" >&2
    exit 1
  fi
}

restore_rootfs_templates() {
  local i
  for ((i = ${#ROOTFS_PATHS[@]} - 1; i >= 0; i--)); do
    if [[ "${KEEP_PROBLEM_ROOTFS}" == "1" ]]; then
      continue
    fi
    if [[ "${ROOTFS_HAD[i]}" == "1" && -f "${ROOTFS_BACKUPS[i]}" ]]; then
      rm -f "${ROOTFS_PATHS[i]}"
      mv "${ROOTFS_BACKUPS[i]}" "${ROOTFS_PATHS[i]}"
    elif [[ "${ROOTFS_HAD[i]}" == "0" ]]; then
      rm -f "${ROOTFS_PATHS[i]}"
    fi
  done
}

node_instance_dir() {
  local node="$1"
  local base="${DATA_DIR}/instances/${TICKET_ID}"
  if [[ "${#ROOTFS_NAMES[@]}" -eq 1 && "${node}" == "default" ]]; then
    printf '%s\n' "${base}"
  else
    printf '%s\n' "${base}/nodes/${node}"
  fi
}

wait_node_log_contains() {
  local node="$1"
  local marker="$2"
  local timeout="$3"
  wait_log_contains "$(node_instance_dir "${node}")" "${marker}" "${timeout}"
}

assert_node_markers() {
  local node
  local marker
  for node in "${ROOTFS_NAMES[@]}"; do
    for marker in \
      "HITSC_REUNIQUE_READY" \
      "machine-id regenerated" \
      "systemd random-seed regenerated" \
      "ssh host keys regenerated"; do
      if ! wait_node_log_contains "${node}" "${marker}" "${RESTORE_TIMEOUT}"; then
        echo "node ${node} log does not contain ${marker}" >&2
        tail_logs "$(node_instance_dir "${node}")" >&2
        exit 1
      fi
    done
  done
}

assert_identity_envs() {
  local node
  local identity_path
  local env_text
  if ! command -v debugfs >/dev/null 2>&1; then
    echo "debugfs not found; skipping identity.env inspection"
    return 0
  fi
  for node in "${ROOTFS_NAMES[@]}"; do
    identity_path="$(node_instance_dir "${node}")/identity.ext4"
    if [[ ! -f "${identity_path}" ]]; then
      echo "identity drive missing for node ${node}: ${identity_path}" >&2
      exit 1
    fi
    echo "== identity.env node=${node}: ${identity_path}"
    env_text="$(debugfs -R 'cat /identity.env' "${identity_path}" 2>/dev/null || true)"
    printf '%s\n' "${env_text}"
    grep -q "HITSC_TICKET_ID=${TICKET_ID}" <<<"${env_text}" || {
      echo "identity.env for node ${node} does not contain ticket id" >&2
      exit 1
    }
    grep -q "HITSC_NODE_NAME=${node}" <<<"${env_text}" || {
      echo "identity.env for node ${node} does not contain node name" >&2
      exit 1
    }
  done
}

cleanup() {
  local rc=$?
  set +e
  for mount_dir in "${MOUNT_DIRS[@]:-}"; do
    if mountpoint -q "${mount_dir}"; then
      umount -R "${mount_dir}" || true
    fi
    rmdir "${mount_dir}" >/dev/null 2>&1 || true
  done
  if [[ -n "${TICKET_ID}" && "${KEEP_TICKET}" != "1" ]]; then
    run_hitsc ticket destroy "${TICKET_ID}" --keep-logs >/dev/null 2>&1 || true
  fi
  if [[ "${KEEP_SNAPSHOT}" != "1" ]]; then
    snapshot_path="${DATA_DIR}/snapshots/${PROBLEM_ID}/${SNAPSHOT_ID}"
    case "${snapshot_path}" in
      "${DATA_DIR}/snapshots/"*) rm -rf "${snapshot_path}" ;;
    esac
  fi
  restore_rootfs_templates
  exit "${rc}"
}
trap cleanup EXIT

echo "== prepare problem rootfs with reunique wait service"
prepare_rootfs_templates

echo "problem=${PROBLEM_ID}"
echo "snapshot=${SNAPSHOT_ID}"
echo "hitsc=${HITSC_BIN}"
if [[ "${REUNIQUE_ROOTFS_FALLBACK}" == "1" ]]; then
  echo "fallback_reunique_rootfs=${REUNIQUE_ROOTFS}"
fi

echo "== prepare reunique_waiting snapshot"
run_hitsc snapshot prepare "${PROBLEM_ID}" \
  --id "${SNAPSHOT_ID}" \
  --profile snapshot-reunique \
  --timeout "${SNAPSHOT_TIMEOUT:-90}" \
  --force

SNAPSHOT_DIR="${DATA_DIR}/snapshots/${PROBLEM_ID}/${SNAPSHOT_ID}"
if ! log_contains "${SNAPSHOT_DIR}" "HITSC_REUNIQUE_WAITING"; then
  echo "snapshot log does not contain HITSC_REUNIQUE_WAITING under ${SNAPSHOT_DIR}" >&2
  tail_logs "${SNAPSHOT_DIR}" >&2
  exit 1
fi

echo "== issue ticket"
issue_json="$(run_hitsc ticket issue "${PROBLEM_ID}")"
printf '%s\n' "${issue_json}"
TICKET_ID="$(printf '%s\n' "${issue_json}" | sed -n 's/.*"id": *"\([^"]*\)".*/\1/p' | head -n 1)"
if [[ -z "${TICKET_ID}" ]]; then
  echo "failed to parse ticket id" >&2
  exit 1
fi

echo "== start from snapshot"
env HITSC_RUNTIME_BACKEND=snapshot-restore \
  HITSC_SNAPSHOT_ID="${SNAPSHOT_ID}" \
  HITSC_SNAPSHOT_PROFILE=snapshot-reunique \
  "${HITSC_BIN}" --data-dir "${DATA_DIR}" ticket start "${TICKET_ID}"

INSTANCE_DIR="${DATA_DIR}/instances/${TICKET_ID}"
assert_node_markers
assert_identity_envs

echo "== status"
wait_ticket_running "${TICKET_ID}" "${RESTORE_TIMEOUT}"
run_hitsc ticket status "${TICKET_ID}"

cat <<EOF
PASS: reunique_waiting snapshot restore test passed
ticket=${TICKET_ID}
snapshot=${SNAPSHOT_ID}
snapshot_dir=${SNAPSHOT_DIR}
instance_dir=${INSTANCE_DIR}
EOF
