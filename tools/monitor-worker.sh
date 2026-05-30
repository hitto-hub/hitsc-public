#!/usr/bin/env bash
set -euo pipefail

DATA_DIR="${DATA_DIR:-/var/lib/hitsc-firecracker}"
COMPACT="${COMPACT:-0}"

firecracker_count() {
  pgrep -c firecracker 2>/dev/null || true
}

namespace_count() {
  ip netns list 2>/dev/null | wc -l
}

root_hitsc_link_count() {
  ip -br link 2>/dev/null |
    awk '$1 ~ /^(tap|br|vn|vr)[0-9a-f]{10}(@.*)?$/ {count++} END {print count+0}'
}

namespace_hitsc_link_count() {
  local namespace count total=0
  if [[ "${EUID}" -ne 0 ]]; then
    echo "permission-required"
    return 0
  fi
  while IFS= read -r namespace; do
    [[ -n "${namespace}" ]] || continue
    count="$(
      ip netns exec "${namespace}" ip -br link 2>/dev/null |
        awk '$1 ~ /^(tap|br|vn|vr)[0-9a-f]{10}(@.*)?$/ {count++} END {print count+0}'
    )"
    total="$((total + count))"
  done < <(ip netns list 2>/dev/null | awk '{print $1}')
  printf '%s\n' "${total}"
}

print_ticket_summary() {
  if ! command -v hitsc >/dev/null 2>&1; then
    echo "tickets: hitsc command not found"
    return
  fi
  if [[ "${EUID}" -ne 0 ]]; then
    echo "tickets: run as root or use sudo"
    return
  fi
  hitsc ticket list 2>/dev/null |
    awk '
      NR == 1 {next}
      NF == 0 {next}
      {
        total++
        status[$2]++
        problem[$3]++
      }
      END {
        printf "tickets_total: %d\n", total+0
        printf "tickets_by_status:"
        if (length(status) == 0) {
          printf " none"
        } else {
          for (s in status) {
            printf " %s=%d", s, status[s]
          }
        }
        printf "\n"
        printf "tickets_by_problem:"
        if (length(problem) == 0) {
          printf " none"
        } else {
          for (p in problem) {
            printf " %s=%d", p, problem[p]
          }
        }
        printf "\n"
      }'
}

if [[ "${COMPACT}" == "1" ]]; then
  echo "== HITSC compact monitor =="
  date
  uptime
  printf 'loadavg: '
  cat /proc/loadavg
  printf 'cpu_cores: '
  nproc
  free -h | awk 'NR <= 2 {print}'
  df -h "${DATA_DIR}" 2>/dev/null | awk 'NR <= 2 {print}' || df -h / | awk 'NR <= 2 {print}'
  printf 'firecracker_processes: '
  firecracker_count
  printf 'network_namespaces: '
  namespace_count
  printf 'root_hitsc_links: '
  root_hitsc_link_count
  printf 'namespace_hitsc_links: '
  namespace_hitsc_link_count
  print_ticket_summary
  exit 0
fi

echo "== time =="
date

echo
echo "== uptime/load =="
uptime
printf 'loadavg: '
cat /proc/loadavg
printf 'cpu cores: '
nproc

echo
echo "== memory =="
free -h

echo
echo "== disk =="
df -h "${DATA_DIR}" 2>/dev/null || df -h /

echo
echo "== hitsc resources =="
printf 'firecracker_processes: '
firecracker_count
printf 'network_namespaces: '
namespace_count
printf 'root_hitsc_links: '
root_hitsc_link_count
printf 'namespace_hitsc_links: '
namespace_hitsc_link_count

echo
echo "== top firecracker/rss =="
ps -eo pid,stat,rss,etime,cmd --sort=-rss |
  awk 'NR == 1 || $5 ~ /(^|\/)firecracker$/ {print}' |
  head -n 12

echo
echo "== ticket summary =="
print_ticket_summary

echo
echo "== tickets =="
if command -v hitsc >/dev/null 2>&1; then
  if [[ "${EUID}" -eq 0 ]]; then
    hitsc ticket list || true
  else
    echo "run as root or use: sudo hitsc ticket list"
  fi
else
  echo "hitsc command not found"
fi

echo
echo "== recent instances =="
find "${DATA_DIR}/instances" -maxdepth 3 -name state.json -printf '%T@ %p\n' 2>/dev/null |
  sort -nr |
  head -n 10 |
  awk '{print $2}'

echo
echo "== namespace link detail =="
if [[ "${EUID}" -ne 0 ]]; then
  echo "run as root to inspect namespace links"
  exit 0
fi
while IFS= read -r namespace; do
  [[ -n "${namespace}" ]] || continue
  count="$(
    ip netns exec "${namespace}" ip -br link 2>/dev/null |
      awk '$1 ~ /^(tap|br|vn|vr)[0-9a-f]{10}(@.*)?$/ {count++} END {print count+0}'
  )"
  [[ "${count}" -gt 0 ]] || continue
  printf '%s links=%s\n' "${namespace}" "${count}"
done < <(ip netns list 2>/dev/null | awk '{print $1}' | sort)
