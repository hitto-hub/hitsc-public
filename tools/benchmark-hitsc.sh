#!/usr/bin/env bash
set -euo pipefail

PROBLEM_ID=""
COUNT=1
PARALLEL=1
SCENARIO="start-wait-ssh"
ROOTFS_BACKEND="current"
RUNTIME_BACKEND="direct"
CACHE_STATE="warm"
ARRIVAL_PATTERN="closed-loop"
READY_TIMEOUT=60
SETTLE_SECONDS=0
MONITOR_INTERVAL="0.25"
YES=0

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
HITSC_REPO_DIR="${HITSC_REPO_DIR:-$(cd "${SCRIPT_DIR}/.." && pwd)}"
DATA_DIR="${HITSC_DATA_DIR:-/var/lib/hitsc-firecracker}"
RUN_ID=""
RUN_DIR=""
OUTPUT_DIR=""

usage() {
  cat <<'EOF'
usage: sudo tools/benchmark-hitsc.sh <problem-id> [options]

Options:
  --problem <id>              problem id, alternative to positional argument
  --count <n>                 number of tickets, default: 1
  --parallel <n>              max concurrent operations, default: 1
  --scenario <name>           issue-only|start|start-wait-ssh|start-score|start-score-destroy
  --rootfs-backend <name>     rootfs backend current|copy|reflink, default: current
  --runtime-backend <name>    runtime backend direct|snapshot-restore, default: direct
  --cache-state <name>        warm|cold-ish label, default: warm
  --arrival-pattern <name>    closed-loop|burst label, default: closed-loop
  --ready-timeout <seconds>   SSH/status readiness timeout, default: 60
  --settle-seconds <seconds>  optional sleep after start, default: 0
  --output-dir <dir>          base output dir, default: $HITSC_DATA_DIR/metadata/benchmarks
  --run-id <id>               run id, default: bench-<problem>-<timestamp>
  --yes                       actually run

Environment:
  HITSC_DATA_DIR              data dir, default: /var/lib/hitsc-firecracker
  HITSC_ROOTFS_BACKEND        actual rootfs backend; overrides --rootfs-backend when set
  HITSC_RUNTIME_BACKEND       actual runtime backend; overrides --runtime-backend when set
  HITSC_SNAPSHOT_ID           prepared snapshot id; default is latest
  HITSC_SNAPSHOT_ROOTFS       manual snapshot rootfs path for snapshot-restore
  HITSC_SNAPSHOT_STATE        manual snapshot state file for snapshot-restore
  HITSC_SNAPSHOT_MEM          manual snapshot memory file for snapshot-restore
  HITSC_REPO_DIR              repository dir, default: parent of tools/
EOF
}

die() {
  echo "error: $*" >&2
  exit 1
}

require_root() {
  [[ "${EUID}" -eq 0 ]] || die "run as root; benchmark intentionally does not call sudo internally"
}

require_cmd() {
  local missing=0
  for cmd in "$@"; do
    if ! command -v "${cmd}" >/dev/null 2>&1; then
      echo "missing command: ${cmd}" >&2
      missing=1
    fi
  done
  [[ "${missing}" -eq 0 ]] || exit 1
}

positive_int() {
  [[ "$2" =~ ^[0-9]+$ && "$2" -ge 1 ]] || die "$1 must be a positive integer: $2"
}

nonnegative_int() {
  [[ "$2" =~ ^[0-9]+$ ]] || die "$1 must be a non-negative integer: $2"
}

iso_now() {
  date --iso-8601=ns
}

now_ns() {
  date +%s%N
}

duration_ms() {
  local start_ns="$1" end_ns="$2"
  echo "$(( (end_ns - start_ns) / 1000000 ))"
}

safe_id() {
  printf '%s' "$1" | tr -c 'A-Za-z0-9._-' '_'
}

log() {
  printf '[%(%H:%M:%S)T] %s\n' -1 "$*"
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --problem) PROBLEM_ID="${2:?}"; shift 2 ;;
    --count) COUNT="${2:?}"; shift 2 ;;
    --parallel) PARALLEL="${2:?}"; shift 2 ;;
    --scenario) SCENARIO="${2:?}"; shift 2 ;;
    --rootfs-backend) ROOTFS_BACKEND="${2:?}"; shift 2 ;;
    --runtime-backend) RUNTIME_BACKEND="${2:?}"; shift 2 ;;
    --cache-state) CACHE_STATE="${2:?}"; shift 2 ;;
    --arrival-pattern) ARRIVAL_PATTERN="${2:?}"; shift 2 ;;
    --ready-timeout) READY_TIMEOUT="${2:?}"; shift 2 ;;
    --settle-seconds) SETTLE_SECONDS="${2:?}"; shift 2 ;;
    --output-dir) OUTPUT_DIR="${2:?}"; shift 2 ;;
    --run-id) RUN_ID="${2:?}"; shift 2 ;;
    --yes) YES=1; shift ;;
    -h|--help) usage; exit 0 ;;
    --*) die "unknown option: $1" ;;
    *)
      if [[ -z "${PROBLEM_ID}" ]]; then
        PROBLEM_ID="$1"
        shift
      else
        die "unexpected argument: $1"
      fi
      ;;
  esac
done

[[ -n "${PROBLEM_ID}" ]] || { usage >&2; exit 2; }
positive_int COUNT "${COUNT}"
positive_int PARALLEL "${PARALLEL}"
positive_int READY_TIMEOUT "${READY_TIMEOUT}"
nonnegative_int SETTLE_SECONDS "${SETTLE_SECONDS}"

case "${SCENARIO}" in
  issue-only|start|start-wait-ssh|start-score|start-score-destroy) ;;
  *) die "unknown scenario: ${SCENARIO}" ;;
esac

case "${ARRIVAL_PATTERN}" in
  closed-loop|burst) ;;
  *) die "unknown arrival pattern: ${ARRIVAL_PATTERN}" ;;
esac

case "${ROOTFS_BACKEND}" in
  current|copy|reflink) ;;
  *) die "unknown rootfs backend: ${ROOTFS_BACKEND}" ;;
esac

case "${RUNTIME_BACKEND}" in
  direct|snapshot-restore) ;;
  *) die "unknown runtime backend: ${RUNTIME_BACKEND}" ;;
esac

ACTUAL_ROOTFS_BACKEND="${HITSC_ROOTFS_BACKEND:-${ROOTFS_BACKEND}}"
case "${ACTUAL_ROOTFS_BACKEND}" in
  current|copy|reflink) ;;
  *) die "unknown HITSC_ROOTFS_BACKEND: ${ACTUAL_ROOTFS_BACKEND}" ;;
esac
export HITSC_ROOTFS_BACKEND="${ACTUAL_ROOTFS_BACKEND}"

ACTUAL_RUNTIME_BACKEND="${HITSC_RUNTIME_BACKEND:-${RUNTIME_BACKEND}}"
case "${ACTUAL_RUNTIME_BACKEND}" in
  direct|snapshot-restore) ;;
  *) die "unknown HITSC_RUNTIME_BACKEND: ${ACTUAL_RUNTIME_BACKEND}" ;;
esac
export HITSC_RUNTIME_BACKEND="${ACTUAL_RUNTIME_BACKEND}"

SAFE_PROBLEM_ID="$(safe_id "${PROBLEM_ID}")"
RUN_ID="${RUN_ID:-bench-${SAFE_PROBLEM_ID}-$(date +%Y%m%d-%H%M%S)}"
OUTPUT_DIR="${OUTPUT_DIR:-${DATA_DIR}/metadata/benchmarks}"
RUN_DIR="${RUN_DIR:-${OUTPUT_DIR}/${RUN_ID}}"
LOG_FILE="${RUN_DIR}/benchmark.log"
EVENTS_FILE="${RUN_DIR}/events.jsonl"
TIMINGS_FILE="${RUN_DIR}/timings.tsv"
TICKETS_FILE="${RUN_DIR}/tickets.tsv"
FAILURES_FILE="${RUN_DIR}/failures.tsv"
MONITOR_FILE="${RUN_DIR}/monitor-timeseries.tsv"
MEMORY_FILE="${RUN_DIR}/firecracker-memory.tsv"

if [[ "${YES}" != "1" ]]; then
  cat >&2 <<EOF
Benchmark plan:
  problem=${PROBLEM_ID}
  count=${COUNT}
  parallel=${PARALLEL}
  scenario=${SCENARIO}
  arrival_pattern=${ARRIVAL_PATTERN}
  rootfs_backend=${ACTUAL_ROOTFS_BACKEND}
  runtime_backend=${ACTUAL_RUNTIME_BACKEND}
  cache_state=${CACHE_STATE}
  run_dir=${RUN_DIR}

Pass --yes to run.
EOF
  exit 2
fi

require_root
require_cmd hitsc python3 awk sed date tee sort uniq wc df free ip pgrep ps sleep

mkdir -p "${RUN_DIR}/status"
chmod 0700 "${RUN_DIR}" 2>/dev/null || true
: >"${LOG_FILE}"
exec > >(tee -a "${LOG_FILE}") 2>&1

export HITSC_BENCH_EVENTS="${EVENTS_FILE}"
export HITSC_BENCH_RUN_ID="${RUN_ID}"
export HITSC_BENCH_BATCH_ID="${RUN_ID}-b001"
export HITSC_BENCH_ROOTFS_BACKEND="${ACTUAL_ROOTFS_BACKEND}"
export HITSC_BENCH_RUNTIME_BACKEND="${ACTUAL_RUNTIME_BACKEND}"
export HITSC_BENCH_SCENARIO="${SCENARIO}"
export HITSC_BENCH_ARRIVAL_PATTERN="${ARRIVAL_PATTERN}"
export HITSC_BENCH_CACHE_STATE="${CACHE_STATE}"
export HITSC_BENCH_COUNT="${COUNT}"
export HITSC_BENCH_PARALLEL="${PARALLEL}"
if [[ -z "${HITSC_FIRECRACKER_BIN:-}" ]]; then
  if command -v firecracker >/dev/null 2>&1; then
    HITSC_FIRECRACKER_BIN="$(command -v firecracker)"
  elif [[ -x /usr/local/bin/firecracker ]]; then
    HITSC_FIRECRACKER_BIN="/usr/local/bin/firecracker"
  elif [[ -x /usr/bin/firecracker ]]; then
    HITSC_FIRECRACKER_BIN="/usr/bin/firecracker"
  fi
  export HITSC_FIRECRACKER_BIN
fi

timings_header() {
  printf '%s\n' 'run_id	batch_id	trial_id	ticket_id	problem_id	node	rootfs_backend	runtime_backend	scenario	arrival_pattern	cache_state	count	parallel	phase	started_at	finished_at	duration_ms	result	error	host_id	hitsc_commit	firecracker_version	kernel_sha256	rootfs_sha256	rootfs_size_bytes'
}

append_timing() {
  local trial_id="$1" ticket_id="$2" phase="$3" started_at="$4" finished_at="$5" duration="$6" result="$7" error="$8"
  local clean_error
  clean_error="$(sanitize_field "${error}")"
  printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' \
    "${RUN_ID}" "${HITSC_BENCH_BATCH_ID}" "${trial_id}" "${ticket_id}" "${PROBLEM_ID}" "" \
    "${ACTUAL_ROOTFS_BACKEND}" "${ACTUAL_RUNTIME_BACKEND}" "${SCENARIO}" "${ARRIVAL_PATTERN}" "${CACHE_STATE}" \
    "${COUNT}" "${PARALLEL}" "${phase}" "${started_at}" "${finished_at}" "${duration}" "${result}" "${clean_error}" \
    "$(hostname)" "$(git -C "${HITSC_REPO_DIR}" rev-parse --short HEAD 2>/dev/null || true)" \
    "$("${HITSC_FIRECRACKER_BIN:-firecracker}" --version 2>/dev/null | head -n 1 || true)" "" "" "" >>"${TIMINGS_FILE}"
}

append_failure() {
  local trial_id="$1" ticket_id="$2" phase="$3" message="$4"
  printf '%s\t%s\t%s\t%s\n' "${trial_id}" "${ticket_id}" "${phase}" "$(sanitize_field "${message}")" >>"${FAILURES_FILE}"
}

sanitize_field() {
  printf '%s' "$1" | tr '\t\r\n' ' '
}

write_environment() {
  python3 - "$RUN_DIR" "$PROBLEM_ID" "$COUNT" "$PARALLEL" "$SCENARIO" "$ACTUAL_ROOTFS_BACKEND" "$ACTUAL_RUNTIME_BACKEND" "$CACHE_STATE" "$ARRIVAL_PATTERN" <<'PY'
import json, os, platform, shutil, subprocess, sys
from pathlib import Path

run_dir, problem, count, parallel, scenario, rootfs_backend, runtime_backend, cache_state, arrival_pattern = sys.argv[1:]

def run(cmd):
    try:
        return subprocess.check_output(cmd, text=True, stderr=subprocess.STDOUT).strip()
    except Exception:
        return ""

def first_line(value):
    return value.splitlines()[0] if value.splitlines() else ""

env = {
    "run": {
        "run_id": os.environ.get("HITSC_BENCH_RUN_ID", ""),
        "batch_id": os.environ.get("HITSC_BENCH_BATCH_ID", ""),
        "problem_id": problem,
        "count": int(count),
        "parallel": int(parallel),
        "scenario": scenario,
        "rootfs_backend": rootfs_backend,
        "runtime_backend": runtime_backend,
        "cache_state": cache_state,
        "arrival_pattern": arrival_pattern,
    },
    "host": {
        "hostname": platform.node(),
        "kernel": platform.release(),
        "platform": platform.platform(),
        "cpu_cores": os.cpu_count(),
        "loadavg": run(["cat", "/proc/loadavg"]),
        "memory": run(["free", "-b"]),
        "disk": run(["df", "-B1", os.environ.get("HITSC_DATA_DIR", "/var/lib/hitsc-firecracker")]),
    },
    "software": {
        "hitsc": shutil.which("hitsc") or "",
        "hitsc_commit": run(["git", "-C", os.environ.get("HITSC_REPO_DIR", "."), "rev-parse", "HEAD"]),
        "go_version": run(["go", "version"]),
        "firecracker_version": first_line(run([os.environ.get("HITSC_FIRECRACKER_BIN") or "firecracker", "--version"])),
        "ip_version": run(["ip", "-V"]),
        "iptables_version": run(["iptables", "--version"]),
    },
}
Path(run_dir, "environment.json").write_text(json.dumps(env, ensure_ascii=False, indent=2) + "\n")
Path(run_dir, "environment.txt").write_text("\n".join(f"{k}={v}" for k, v in {
    "run_id": env["run"]["run_id"],
    "problem": problem,
    "count": count,
    "parallel": parallel,
    "scenario": scenario,
    "rootfs_backend": rootfs_backend,
    "runtime_backend": runtime_backend,
    "cache_state": cache_state,
    "arrival_pattern": arrival_pattern,
    "hostname": env["host"]["hostname"],
    "kernel": env["host"]["kernel"],
}.items()) + "\n")
PY
}

resource_count_links() {
  local total=0 ns count
  while IFS= read -r ns; do
    [[ -n "${ns}" ]] || continue
    count="$(ip netns exec "${ns}" ip -br link 2>/dev/null | awk '$1 ~ /^(tap|br|vn|vr)[0-9a-f]{10}(@.*)?$/ {c++} END {print c+0}')"
    total="$((total + count))"
  done < <(ip netns list 2>/dev/null | awk '{print $1}')
  printf '%s\n' "${total}"
}

start_monitor() {
  {
    printf '%s\n' 'ts_epoch_ms	load1	load5	load15	runnable	total_threads	last_pid	mem_available_kb	swap_free_kb	disk_used_kb	disk_avail_kb	firecracker_processes	netns_count	namespace_hitsc_links	cpu_user_jiffies	cpu_system_jiffies	cpu_iowait_jiffies	io_pressure_some	io_pressure_full	memory_pressure_some	memory_pressure_full'
    while true; do
      ts_ms="$(date +%s%3N)"
      read -r load1 load5 load15 runnable total_threads last_pid < /proc/loadavg
      mem_available="$(awk '/MemAvailable:/ {print $2}' /proc/meminfo)"
      swap_free="$(awk '/SwapFree:/ {print $2}' /proc/meminfo)"
      read -r disk_used disk_avail < <(df -Pk "${DATA_DIR}" 2>/dev/null | awk 'NR==2 {print $3, $4}')
      fc_count="$(pgrep -c firecracker 2>/dev/null || true)"
      netns_count="$(ip netns list 2>/dev/null | wc -l)"
      ns_links="$(resource_count_links)"
      read -r _ cpu_user _ cpu_system _ cpu_iowait _ < /proc/stat
      io_some="$(awk '/some/ {print $2}' /proc/pressure/io 2>/dev/null | sed 's/avg10=//' || true)"
      io_full="$(awk '/full/ {print $2}' /proc/pressure/io 2>/dev/null | sed 's/avg10=//' || true)"
      mem_some="$(awk '/some/ {print $2}' /proc/pressure/memory 2>/dev/null | sed 's/avg10=//' || true)"
      mem_full="$(awk '/full/ {print $2}' /proc/pressure/memory 2>/dev/null | sed 's/avg10=//' || true)"
      printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' \
        "${ts_ms}" "${load1}" "${load5}" "${load15}" "${runnable}" "${total_threads}" "${last_pid}" \
        "${mem_available:-0}" "${swap_free:-0}" "${disk_used:-0}" "${disk_avail:-0}" \
        "${fc_count:-0}" "${netns_count:-0}" "${ns_links:-0}" \
        "${cpu_user:-0}" "${cpu_system:-0}" "${cpu_iowait:-0}" \
        "${io_some:-}" "${io_full:-}" "${mem_some:-}" "${mem_full:-}"
      sleep "${MONITOR_INTERVAL}"
    done
  } >"${MONITOR_FILE}" &
  MONITOR_PID="$!"
}

stop_monitor() {
  if [[ -n "${MONITOR_PID:-}" ]]; then
    kill "${MONITOR_PID}" 2>/dev/null || true
    wait "${MONITOR_PID}" 2>/dev/null || true
  fi
}

memory_snapshot() {
  local label="$1"
  if [[ ! -x "${SCRIPT_DIR}/measure-firecracker-memory.sh" ]]; then
    return 0
  fi
  if [[ -s "${MEMORY_FILE}" ]]; then
    "${SCRIPT_DIR}/measure-firecracker-memory.sh" --label "${label}" --no-header >>"${MEMORY_FILE}" 2>/dev/null || true
  else
    "${SCRIPT_DIR}/measure-firecracker-memory.sh" --label "${label}" >>"${MEMORY_FILE}" 2>/dev/null || true
  fi
}

ticket_id_from_json() {
  python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])'
}

ticket_running() {
  local ticket="$1"
  hitsc ticket status "${ticket}" >"${RUN_DIR}/status/${ticket}.json" 2>"${RUN_DIR}/status/${ticket}.stderr" || return 1
  python3 - "$RUN_DIR/status/${ticket}.json" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1]))
instances = doc.get("instances") or []
if instances and all(i.get("status") == "RUNNING" for i in instances):
    raise SystemExit(0)
raise SystemExit(1)
PY
}

run_limited() {
  local fn="$1"
  local limit="$2"
  local pids=()
  local live new_pids pid
  while read -r trial_id ticket_id; do
    [[ -n "${ticket_id}" ]] || continue
    (
      export HITSC_BENCH_TRIAL_ID="${trial_id}"
      "${fn}" "${trial_id}" "${ticket_id}"
    ) &
    pids+=("$!")
    while true; do
      live=0
      new_pids=()
      for pid in "${pids[@]}"; do
        if kill -0 "${pid}" 2>/dev/null; then
          live="$((live + 1))"
          new_pids+=("${pid}")
        fi
      done
      pids=("${new_pids[@]}")
      [[ "${live}" -lt "${limit}" ]] && break
      sleep 0.05
    done
  done < <(tail -n +2 "${TICKETS_FILE}")
  for pid in "${pids[@]}"; do
    wait "${pid}" || true
  done
}

issue_tickets() {
  for i in $(seq 1 "${COUNT}"); do
    local trial_id ticket_id started_at finished_at start_ns end_ns duration result error output
    trial_id="$(printf 'trial-%05d' "${i}")"
    export HITSC_BENCH_TRIAL_ID="${trial_id}"
    started_at="$(iso_now)"
    start_ns="$(now_ns)"
    result="OK"
    error=""
    if ! output="$(hitsc ticket issue "${PROBLEM_ID}" --purpose "benchmark:${RUN_ID}:${trial_id}" 2>&1)"; then
      result="ERROR"
      error="${output}"
      ticket_id=""
    else
      if ! ticket_id="$(printf '%s\n' "${output}" | ticket_id_from_json 2>/dev/null)"; then
        result="ERROR"
        error="failed to parse ticket id: ${output}"
        ticket_id=""
      fi
    fi
    end_ns="$(now_ns)"
    finished_at="$(iso_now)"
    duration="$(duration_ms "${start_ns}" "${end_ns}")"
    append_timing "${trial_id}" "${ticket_id}" "issue_command" "${started_at}" "${finished_at}" "${duration}" "${result}" "${error}"
    if [[ "${result}" == "OK" && -n "${ticket_id}" ]]; then
      printf '%s\t%s\n' "${trial_id}" "${ticket_id}" >>"${TICKETS_FILE}"
      log "issued ${trial_id} ${ticket_id}"
    else
      append_failure "${trial_id}" "" "issue" "${error}"
      log "issue failed ${trial_id}: ${error}"
    fi
  done
}

start_ticket() {
  local trial_id="$1" ticket_id="$2"
  timed_hitsc "${trial_id}" "${ticket_id}" "start_command" hitsc ticket start "${ticket_id}"
}

start_ticket_and_wait() {
  local trial_id="$1" ticket_id="$2"
  local readiness_started_at readiness_start_ns
  readiness_started_at="$(iso_now)"
  readiness_start_ns="$(now_ns)"
  if ! timed_hitsc "${trial_id}" "${ticket_id}" "start_command" hitsc ticket start "${ticket_id}"; then
    return 1
  fi
  wait_ticket_ready_since "${trial_id}" "${ticket_id}" "${readiness_started_at}" "${readiness_start_ns}"
}

score_ticket() {
  local trial_id="$1" ticket_id="$2"
  timed_hitsc "${trial_id}" "${ticket_id}" "score_command" hitsc ticket score "${ticket_id}"
}

destroy_ticket() {
  local trial_id="$1" ticket_id="$2"
  timed_hitsc "${trial_id}" "${ticket_id}" "destroy_command" hitsc ticket destroy "${ticket_id}"
}

wait_ticket_ready() {
  local trial_id="$1" ticket_id="$2"
  local started_at start_ns
  started_at="$(iso_now)"
  start_ns="$(now_ns)"
  wait_ticket_ready_since "${trial_id}" "${ticket_id}" "${started_at}" "${start_ns}"
}

wait_ticket_ready_since() {
  local trial_id="$1" ticket_id="$2" started_at="$3" start_ns="$4"
  local finished_at end_ns duration result error deadline
  result="ERROR"
  error="ssh readiness timed out"
  deadline=$((SECONDS + READY_TIMEOUT))
  while [[ "${SECONDS}" -lt "${deadline}" ]]; do
    if ticket_running "${ticket_id}"; then
      result="OK"
      error=""
      break
    fi
    sleep 1
  done
  end_ns="$(now_ns)"
  finished_at="$(iso_now)"
  duration="$(duration_ms "${start_ns}" "${end_ns}")"
  append_timing "${trial_id}" "${ticket_id}" "ssh_ready" "${started_at}" "${finished_at}" "${duration}" "${result}" "${error}"
  [[ "${result}" == "OK" ]] || append_failure "${trial_id}" "${ticket_id}" "ssh_ready" "${error}"
}

timed_hitsc() {
  local trial_id="$1" ticket_id="$2" phase="$3"
  shift 3
  local started_at finished_at start_ns end_ns duration result error output
  started_at="$(iso_now)"
  start_ns="$(now_ns)"
  result="OK"
  error=""
  if ! output="$("$@" 2>&1)"; then
    result="ERROR"
    error="${output}"
  fi
  end_ns="$(now_ns)"
  finished_at="$(iso_now)"
  duration="$(duration_ms "${start_ns}" "${end_ns}")"
  append_timing "${trial_id}" "${ticket_id}" "${phase}" "${started_at}" "${finished_at}" "${duration}" "${result}" "${error}"
  if [[ "${result}" == "ERROR" ]]; then
    append_failure "${trial_id}" "${ticket_id}" "${phase}" "${error}"
  fi
  printf '%s\n' "${output}" >"${RUN_DIR}/status/${ticket_id}.${phase}.out"
  [[ "${result}" == "OK" ]]
}

log "HITSC benchmark"
log "run_dir=${RUN_DIR}"
timings_header >"${TIMINGS_FILE}"
printf '%s\n' 'trial_id	ticket_id' >"${TICKETS_FILE}"
printf '%s\n' 'trial_id	ticket_id	phase	error' >"${FAILURES_FILE}"
write_environment
"${SCRIPT_DIR}/monitor-worker.sh" >"${RUN_DIR}/monitor-before.txt" 2>&1 || true
memory_snapshot before
start_monitor
trap stop_monitor EXIT

issue_tickets
memory_snapshot after-issue

if [[ "${SCENARIO}" == "issue-only" ]]; then
  :
else
  start_parallel="${PARALLEL}"
  [[ "${ARRIVAL_PATTERN}" == "burst" ]] && start_parallel="${COUNT}"
  if [[ "${SCENARIO}" == "start-wait-ssh" || "${SCENARIO}" == "start-score" || "${SCENARIO}" == "start-score-destroy" ]]; then
    run_limited start_ticket_and_wait "${start_parallel}"
  else
    run_limited start_ticket "${start_parallel}"
  fi
  memory_snapshot after-start
  if [[ "${SETTLE_SECONDS}" -gt 0 ]]; then
    sleep "${SETTLE_SECONDS}"
    memory_snapshot after-settle
  fi

  if [[ "${SCENARIO}" == "start-score" || "${SCENARIO}" == "start-score-destroy" ]]; then
    run_limited score_ticket "${PARALLEL}"
    memory_snapshot after-score
  fi
  if [[ "${SCENARIO}" == "start-score-destroy" ]]; then
    run_limited destroy_ticket "${PARALLEL}"
    memory_snapshot after-destroy
  fi
fi

stop_monitor
"${SCRIPT_DIR}/monitor-worker.sh" >"${RUN_DIR}/monitor-after.txt" 2>&1 || true
memory_snapshot after

if [[ -x "${SCRIPT_DIR}/analyze-benchmark.py" ]]; then
  "${SCRIPT_DIR}/analyze-benchmark.py" "${RUN_DIR}" | tee "${RUN_DIR}/summary.printed.json"
fi

log "benchmark complete: ${RUN_DIR}"
