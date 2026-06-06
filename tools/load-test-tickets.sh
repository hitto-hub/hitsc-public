#!/usr/bin/env bash
set -euo pipefail

PROBLEM_ID="${1:-smoke-001}"
COUNT="${2:-5}"
PARALLEL="${3:-1}"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
HITSC_REPO_DIR="${HITSC_REPO_DIR:-$(cd "${SCRIPT_DIR}/.." && pwd)}"
MONITOR_WORKER="${MONITOR_WORKER:-${HITSC_REPO_DIR}/tools/monitor-worker.sh}"
RUN_ID="${RUN_ID:-$(date +%Y%m%d-%H%M%S)}"
DATA_DIR="${HITSC_DATA_DIR:-/var/lib/hitsc-firecracker}"
SAFE_PROBLEM_ID="$(printf '%s' "${PROBLEM_ID}" | tr -c 'A-Za-z0-9._-' '_')"
LOG_DIR="${LOG_DIR:-${DATA_DIR}/metadata/load-tests}"
RUN_DIR="${RUN_DIR:-${LOG_DIR}/${SAFE_PROBLEM_ID}-${RUN_ID}}"
LOG_FILE="${LOG_FILE:-${RUN_DIR}/load-test.log}"
TIMINGS_FILE="${TIMINGS_FILE:-${RUN_DIR}/timings.tsv}"
TICKETS_FILE="${TICKETS_FILE:-${RUN_DIR}/tickets.txt}"
SCORE="${SCORE:-1}"
DESTROY="${DESTROY:-0}"
SETTLE_SECONDS="${SETTLE_SECONDS:-30}"
USER_COUNT="${USER_COUNT:-0}"
USER_PREFIX="${USER_PREFIX:-load-user}"

setup_logging() {
  mkdir -p "${RUN_DIR}"
  chmod 0700 "${LOG_DIR}" "${RUN_DIR}" 2>/dev/null || true
  : >"${LOG_FILE}"
  exec > >(tee -a "${LOG_FILE}") 2>&1
}

require_root() {
  if [[ "${EUID}" -ne 0 ]]; then
    echo "run as root: sudo $0 ${PROBLEM_ID} ${COUNT} ${PARALLEL}" >&2
    echo "This script intentionally does not call sudo internally." >&2
    exit 1
  fi
}

require_cmd() {
  local missing=0
  for cmd in "$@"; do
    if ! command -v "${cmd}" >/dev/null 2>&1; then
      echo "missing command: ${cmd}" >&2
      missing=1
    fi
  done
  if [[ "${missing}" -ne 0 ]]; then
    exit 1
  fi
}

validate_number() {
  local name="$1"
  local value="$2"
  if [[ ! "${value}" =~ ^[0-9]+$ || "${value}" -lt 1 ]]; then
    echo "${name} must be a positive integer: ${value}" >&2
    exit 1
  fi
}

validate_nonnegative_number() {
  local name="$1"
  local value="$2"
  if [[ ! "${value}" =~ ^[0-9]+$ ]]; then
    echo "${name} must be a non-negative integer: ${value}" >&2
    exit 1
  fi
}

log() {
  printf '[%(%H:%M:%S)T] %s\n' -1 "$*"
}

write_environment_snapshot() {
  {
    echo "run_id=${RUN_ID}"
    echo "problem=${PROBLEM_ID}"
    echo "count=${COUNT}"
    echo "parallel=${PARALLEL}"
    echo "score=${SCORE}"
    echo "destroy=${DESTROY}"
    echo "settle_seconds=${SETTLE_SECONDS}"
    echo "user_count=${USER_COUNT}"
    echo "user_prefix=${USER_PREFIX}"
    echo "data_dir=${DATA_DIR}"
    echo "run_dir=${RUN_DIR}"
    echo "log_file=${LOG_FILE}"
    echo "tickets_file=${TICKETS_FILE}"
    echo "timings_file=${TIMINGS_FILE}"
    echo "hitsc_repo_dir=${HITSC_REPO_DIR}"
    echo "monitor_worker=${MONITOR_WORKER}"
    echo "hitsc=$(command -v hitsc 2>/dev/null || true)"
    echo "uname=$(uname -a)"
    echo "cpu_cores=$(nproc)"
    echo "loadavg=$(cat /proc/loadavg)"
  } >"${RUN_DIR}/environment.txt"
}

monitor_snapshot() {
  local name="$1"
  local output="${RUN_DIR}/monitor-${name}.txt"
  log "monitor snapshot: ${name} -> ${output}"
  if [[ -x "${MONITOR_WORKER}" ]]; then
    COMPACT=1 "${MONITOR_WORKER}" | tee "${output}" || true
  else
    echo "monitor worker not found or not executable: ${MONITOR_WORKER}" | tee "${output}"
  fi
}

ticket_id_from_json() {
  sed -n 's/^[[:space:]]*"id":[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1
}

run_parallel() {
  local label="$1"
  local command="$2"
  local stage_start_ns stage_end_ns stage_elapsed_ms
  if [[ ! -s "${TICKETS_FILE}" ]]; then
    echo "tickets file is empty: ${TICKETS_FILE}" >&2
    exit 1
  fi
  log "${label}: parallel=${PARALLEL}"
  stage_start_ns="$(date +%s%N)"
  xargs -r -P "${PARALLEL}" -I{} bash -c '
    set -euo pipefail
    ticket="$1"
    command="$2"
    label="$3"
    timings_file="$4"
    printf "[%(%H:%M:%S)T] %s %s begin\n" -1 "${label}" "${ticket}"
    start_ns="$(date +%s%N)"
    hitsc ticket "${command}" "${ticket}"
    end_ns="$(date +%s%N)"
    elapsed_ms="$(( (end_ns - start_ns) / 1000000 ))"
    printf "%s\t%s\t%s\n" "${label}" "${ticket}" "${elapsed_ms}" >>"${timings_file}"
    printf "[%(%H:%M:%S)T] %s %s done elapsed_ms=%s\n" -1 "${label}" "${ticket}" "${elapsed_ms}"
  ' _ "{}" "${command}" "${label}" "${TIMINGS_FILE}" <"${TICKETS_FILE}"
  stage_end_ns="$(date +%s%N)"
  stage_elapsed_ms="$(( (stage_end_ns - stage_start_ns) / 1000000 ))"
  log "${label}: wall_elapsed_ms=${stage_elapsed_ms}"
  timing_summary "${label}"
}

timing_summary() {
  local label="$1"
  log "${label}: timing summary"
  awk -F '\t' -v label="${label}" '
    $1 == label {
      count++
      value = $3 + 0
      sum += value
      if (count == 1 || value < min) min = value
      if (count == 1 || value > max) max = value
    }
    END {
      if (count == 0) {
        printf "%s_count: 0\n", label
        exit
      }
      printf "%s_count: %d\n", label, count
      printf "%s_min_ms: %d\n", label, min
      printf "%s_max_ms: %d\n", label, max
      printf "%s_avg_ms: %.1f\n", label, sum / count
    }
  ' "${TIMINGS_FILE}"
}

status_snapshot() {
  local name="$1"
  local dir="${RUN_DIR}/status-${name}"
  local ticket json stderr_file
  mkdir -p "${dir}"
  log "status snapshot: ${name} -> ${dir}"
  while IFS= read -r ticket; do
    [[ -n "${ticket}" ]] || continue
    json="${dir}/${ticket}.json"
    stderr_file="${dir}/${ticket}.stderr"
    if hitsc ticket status "${ticket}" >"${json}" 2>"${stderr_file}"; then
      if command -v jq >/dev/null 2>&1; then
        jq -r '
          "ticket=\(.ticket.id) status=\(.ticket.status)",
          (.instances[]? | "node=\(.node_name // "default") status=\(.status) guest_ip=\(.guest_ip)")
        ' "${json}" || true
      else
        sed -n \
          -e 's/^[[:space:]]*"id":[[:space:]]*"\([^"]*\)".*/ticket=\1/p' \
          -e 's/^[[:space:]]*"status":[[:space:]]*"\([^"]*\)".*/status=\1/p' \
          -e 's/^[[:space:]]*"node_name":[[:space:]]*"\([^"]*\)".*/node=\1/p' \
          -e 's/^[[:space:]]*"guest_ip":[[:space:]]*"\([^"]*\)".*/guest_ip=\1/p' \
          "${json}"
      fi
    else
      printf 'ticket=%s status_error=%s\n' "${ticket}" "$(tr '\n' ' ' <"${stderr_file}")"
    fi
  done <"${TICKETS_FILE}"

  if command -v jq >/dev/null 2>&1; then
    {
      echo "ticket_status_counts:"
      jq -r '.ticket.status' "${dir}"/*.json 2>/dev/null | sort | uniq -c || true
      echo "node_status_counts:"
      jq -r '.instances[]?.status' "${dir}"/*.json 2>/dev/null | sort | uniq -c || true
    } | tee "${dir}/summary.txt"
  fi
}

require_root
setup_logging
require_cmd hitsc xargs date sed awk tee sort uniq nproc uname seq sleep cat
validate_number COUNT "${COUNT}"
validate_number PARALLEL "${PARALLEL}"
validate_nonnegative_number SETTLE_SECONDS "${SETTLE_SECONDS}"
validate_nonnegative_number USER_COUNT "${USER_COUNT}"

log "HITSC load test"
log "problem=${PROBLEM_ID} count=${COUNT} parallel=${PARALLEL} score=${SCORE} destroy=${DESTROY} settle_seconds=${SETTLE_SECONDS} user_count=${USER_COUNT} user_prefix=${USER_PREFIX}"
log "run_dir=${RUN_DIR}"
log "log_file=${LOG_FILE}"
log "tickets=${TICKETS_FILE}"
log "timings=${TIMINGS_FILE}"

: >"${TICKETS_FILE}"
: >"${TIMINGS_FILE}"
write_environment_snapshot
monitor_snapshot before

for i in $(seq 1 "${COUNT}"); do
  log "issue ${i}/${COUNT}"
  issue_args=(ticket issue "${PROBLEM_ID}" --purpose "load-${PROBLEM_ID}-${RUN_ID}-${i}")
  if [[ "${USER_COUNT}" -gt 0 ]]; then
    user_index="$(( ((i - 1) % USER_COUNT) + 1 ))"
    assigned_user="$(printf '%s-%03d' "${USER_PREFIX}" "${user_index}")"
    issue_args+=(--assign-to "${assigned_user}")
  fi
  out="$(hitsc "${issue_args[@]}")"
  ticket_id="$(printf '%s\n' "${out}" | ticket_id_from_json)"
  if [[ -z "${ticket_id}" ]]; then
    echo "failed to parse ticket id from:" >&2
    printf '%s\n' "${out}" >&2
    exit 1
  fi
  printf '%s\n' "${ticket_id}" | tee -a "${TICKETS_FILE}"
done

monitor_snapshot after-issue
run_parallel start start

monitor_snapshot after-start
status_snapshot after-start

if [[ "${SETTLE_SECONDS}" -gt 0 ]]; then
  log "settle: sleeping ${SETTLE_SECONDS}s before convergence snapshot"
  sleep "${SETTLE_SECONDS}"
  monitor_snapshot after-settle
  status_snapshot after-settle
fi

if [[ "${SCORE}" == "1" ]]; then
  run_parallel score score
  monitor_snapshot after-score
  status_snapshot after-score
fi

if [[ "${DESTROY}" == "1" ]]; then
  run_parallel destroy destroy
  monitor_snapshot after-destroy
else
  log "leaving tickets running; destroy later with:"
  log "while read -r t; do sudo hitsc ticket destroy \"\$t\"; done < ${TICKETS_FILE}"
fi

log "artifacts saved under ${RUN_DIR}"
log "done"
