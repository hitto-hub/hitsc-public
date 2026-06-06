#!/usr/bin/env bash
set -euo pipefail

LABEL=""
HEADER=1

usage() {
  cat <<'EOF'
usage: tools/measure-firecracker-memory.sh [--label <name>] [--no-header]

Print per-Firecracker memory accounting from /proc/<pid>/smaps_rollup as TSV.
PSS is the main value for snapshot memory sharing because RSS double-counts
shared mapped pages.
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --label) LABEL="${2:?}"; shift 2 ;;
    --no-header) HEADER=0; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "unknown option: $1" >&2; usage >&2; exit 2 ;;
  esac
done

if [[ "${HEADER}" == "1" ]]; then
  printf '%s\n' 'label	ts_epoch_ms	pid	ticket_id	node	rss_kb	pss_kb	pss_anon_kb	pss_file_kb	shared_clean_kb	shared_dirty_kb	private_clean_kb	private_dirty_kb	swap_kb	command'
fi

mapfile -t PIDS < <(pgrep -x firecracker 2>/dev/null || true)
for pid in "${PIDS[@]}"; do
  [[ -r "/proc/${pid}/smaps_rollup" ]] || continue
  cmd="$(tr '\0' ' ' <"/proc/${pid}/cmdline" 2>/dev/null || true)"
  ticket_id=""
  node=""
  if [[ "${cmd}" =~ /instances/([^/[:space:]]+)/nodes/([^/[:space:]]+)/ ]]; then
    ticket_id="${BASH_REMATCH[1]}"
    node="${BASH_REMATCH[2]}"
  elif [[ "${cmd}" =~ /instances/([^/[:space:]]+)/ ]]; then
    ticket_id="${BASH_REMATCH[1]}"
  fi
  values="$(awk '
    function emit(key) { printf "%s%s", sep, (vals[key] == "" ? 0 : vals[key]); sep="\t" }
    /^[A-Za-z_]+:/ {
      key=$1
      sub(/:$/, "", key)
      vals[key]=$2
    }
    END {
      sep=""
      emit("Rss")
      emit("Pss")
      emit("Pss_Anon")
      emit("Pss_File")
      emit("Shared_Clean")
      emit("Shared_Dirty")
      emit("Private_Clean")
      emit("Private_Dirty")
      emit("Swap")
    }
  ' "/proc/${pid}/smaps_rollup")"
  printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\n' \
    "${LABEL}" "$(date +%s%3N)" "${pid}" "${ticket_id}" "${node}" "${values}" "${cmd}"
done
