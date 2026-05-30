#!/usr/bin/env bash
set -euo pipefail

DATA_DIR="${DATA_DIR:-/var/lib/hitsc-firecracker}"
DRY_RUN="${DRY_RUN:-0}"

require_root() {
  if [[ "${EUID}" -ne 0 ]]; then
    echo "run as root: sudo $0" >&2
    exit 1
  fi
}

ensure_safe_data_dir() {
  local data_dir
  data_dir="$(realpath -m "${DATA_DIR}")"
  if [[ "${data_dir}" != "/var/lib/hitsc-firecracker" && "${data_dir}" != /tmp/* ]]; then
    echo "refusing to reset unexpected DATA_DIR: ${data_dir}" >&2
    echo "set DATA_DIR to /var/lib/hitsc-firecracker or a /tmp test directory" >&2
    exit 1
  fi
  DATA_DIR="${data_dir}"
}

run() {
  if [[ "${DRY_RUN}" == "1" ]]; then
    printf 'DRY_RUN:'
    printf ' %q' "$@"
    printf '\n'
    return 0
  fi
  "$@"
}

remove_children() {
  local dir="$1"
  [[ -d "${dir}" ]] || return 0
  if [[ "${DRY_RUN}" == "1" ]]; then
    find "${dir}" -mindepth 1 -maxdepth 1 -print0 | while IFS= read -r -d '' path; do
      run rm -rf -- "${path}"
    done
    return 0
  fi
  find "${dir}" -mindepth 1 -maxdepth 1 -exec rm -rf -- {} +
}

sha10() {
  printf '%s' "$1" | sha1sum | awk '{print substr($1, 1, 10)}'
}

ticket_ids() {
  local path id
  for path in "${DATA_DIR}/tickets"/* "${DATA_DIR}/instances"/*; do
    [[ -e "${path}" ]] || continue
    id="${path##*/}"
    [[ "${id}" =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ ]] || continue
    printf '%s\n' "${id}"
  done | sort -u
}

ticket_namespaces() {
  local ticket namespace
  while IFS= read -r ticket; do
    [[ -n "${ticket}" ]] || continue
    namespace="hn$(sha10 "${ticket}")"
    printf '%s\n' "${namespace}"
  done < <(ticket_ids)

  if [[ "${DATA_DIR}" == "/var/lib/hitsc-firecracker" ]]; then
    ip netns list 2>/dev/null | awk '{print $1}' | awk '/^hn[0-9a-f]{10}$/'
  fi
}

root_veth_names() {
  local ticket
  while IFS= read -r ticket; do
    [[ -n "${ticket}" ]] || continue
    printf 'vr%s\n' "$(sha10 "${ticket}-nat-root")"
  done < <(ticket_ids)

  if [[ "${DATA_DIR}" == "/var/lib/hitsc-firecracker" ]]; then
    ip -o link show 2>/dev/null | awk -F': ' '$2 ~ /^vr[0-9a-f]{10}$/ { sub(/@.*/, "", $2); print $2 }'
  fi
}

iptables_delete_matching() {
  local namespace="$1"
  local table="$2"
  local pattern="$3"
  local rule delete_rule
  local cmd=(iptables)

  if [[ -n "${namespace}" ]]; then
    cmd=(ip netns exec "${namespace}" iptables)
  fi

  while IFS= read -r rule; do
    [[ "${rule}" == -A\ * ]] || continue
    [[ "${rule}" == *"${pattern}"* ]] || continue
    delete_rule="-D ${rule#-A }"
    if [[ -n "${namespace}" ]]; then
      run bash -c 'ip netns exec "$1" iptables -w -t "$2" '"${delete_rule}"'' _ "${namespace}" "${table}" || true
    else
      run bash -c 'iptables -w -t "$1" '"${delete_rule}"'' _ "${table}" || true
    fi
  done < <("${cmd[@]}" -w -t "${table}" -S 2>/dev/null || true)
}

stop_firecracker() {
  local pid cmdline
  [[ -d /proc ]] || return 0
  for proc in /proc/[0-9]*; do
    pid="${proc##*/}"
    [[ -r "${proc}/cmdline" ]] || continue
    cmdline="$(tr '\0' ' ' 2>/dev/null <"${proc}/cmdline" || true)"
    [[ -n "${cmdline}" ]] || continue
    if [[ "${cmdline}" == *firecracker* && "${cmdline}" == *"--api-sock"* && "${cmdline}" == *"${DATA_DIR}/instances/"* ]]; then
      run kill "${pid}" || true
    fi
  done
}

delete_hitsc_taps() {
  local dev
  while IFS= read -r dev; do
    [[ -n "${dev}" ]] || continue
    if [[ "${DRY_RUN}" != "1" ]] && ! ip link show dev "${dev}" >/dev/null 2>&1; then
      continue
    fi
    run ip link delete "${dev}" || true
  done < <(ip -o link show | awk -F': ' '$2 ~ /^tap[0-9a-f]{10}$/ {print $2}')
}

delete_root_iptables() {
  local ticket root_veth
  while IFS= read -r ticket; do
    [[ -n "${ticket}" ]] || continue
    root_veth="vr$(sha10 "${ticket}-nat-root")"
    iptables_delete_matching "" nat "hitsc:${ticket}:"
    iptables_delete_matching "" filter "hitsc:${ticket}:"
    iptables_delete_matching "" nat "${root_veth}"
    iptables_delete_matching "" filter "${root_veth}"
  done < <(ticket_ids)

  if [[ "${DATA_DIR}" == "/var/lib/hitsc-firecracker" ]]; then
    iptables_delete_matching "" nat "hitsc:"
    iptables_delete_matching "" filter "hitsc:"
    while IFS= read -r root_veth; do
      [[ -n "${root_veth}" ]] || continue
      iptables_delete_matching "" nat "${root_veth}"
      iptables_delete_matching "" filter "${root_veth}"
    done < <(root_veth_names)
  fi
}

delete_root_veths() {
  local dev
  while IFS= read -r dev; do
    [[ -n "${dev}" ]] || continue
    if [[ "${DRY_RUN}" != "1" ]] && ! ip link show dev "${dev}" >/dev/null 2>&1; then
      continue
    fi
    run ip link delete "${dev}" || true
  done < <(root_veth_names | sort -u)
}

delete_hitsc_bridges() {
  local dev
  while IFS= read -r dev; do
    [[ -n "${dev}" ]] || continue
    if [[ "${DRY_RUN}" != "1" ]] && ! ip link show dev "${dev}" >/dev/null 2>&1; then
      continue
    fi
    run ip link delete "${dev}" || true
  done < <(ip -o link show 2>/dev/null | awk -F': ' '$2 ~ /^br[0-9a-f]{10}$/ { sub(/@.*/, "", $2); print $2 }')
}

delete_hitsc_namespaces() {
  local namespace
  while IFS= read -r namespace; do
    [[ -n "${namespace}" ]] || continue
    if [[ "${DRY_RUN}" != "1" ]] && ! ip netns exec "${namespace}" true >/dev/null 2>&1; then
      continue
    fi
    iptables_delete_matching "${namespace}" nat "hitsc:"
    iptables_delete_matching "${namespace}" filter "hitsc:"
    run ip netns delete "${namespace}" || true
  done < <(ticket_namespaces | sort -u)
}

require_root
ensure_safe_data_dir

echo "Resetting HITSC worker state under ${DATA_DIR}"
echo "Keeping: problems/, kernels/, rootfs/"
echo "Removing: instances/, tickets/, metadata/hitsc.sqlite3, HITSC netns/TAP/bridge/veth, iptables rules, Firecracker processes"

stop_firecracker
delete_root_iptables
delete_root_veths
delete_hitsc_namespaces
delete_hitsc_taps
delete_hitsc_bridges

run mkdir -p "${DATA_DIR}/instances" "${DATA_DIR}/tickets" "${DATA_DIR}/metadata"
remove_children "${DATA_DIR}/instances"
remove_children "${DATA_DIR}/tickets"
run rm -f -- "${DATA_DIR}/metadata/hitsc.sqlite3"

echo "done"
