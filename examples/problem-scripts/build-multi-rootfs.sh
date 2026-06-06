#!/usr/bin/env bash
set -euo pipefail

# 複数node / 複数rootfs問題向け scripts/build.sh テンプレート。
#
# 使い方:
#   1. このファイルを examples/problems/<problem-id>/scripts/build.sh にコピーする
#   2. NODES、ROOTFS_TEMPLATE_BY_NODE、BASE_ROOTFS_BY_NODE、configure_node_rootfs を編集する
#   3. chmod +x examples/problems/<problem-id>/scripts/build.sh
#   4. sudo hitsc problem build <problem-id>
#
# 注意:
#   problem.yaml の topology.nodes[].image.rootfs_template と、このscriptが作る
#   rootfs template pathを一致させてください。
#   このscriptの責務は、VMを起動することではなく、ticket start / reset --hard
#   でコピー元になるnode別rootfs templateを作ることです。

PROBLEM_ID="${PROBLEM_ID:-multi-node-example-001}"
PROBLEM_DIR="${1:-$(cd "$(dirname "$0")/.." && pwd)}"
FORCE_REBUILD="${FORCE_REBUILD:-0}"
MOUNT_DIR_BASE="${MOUNT_DIR_BASE:-}"

# bash 4+ の連想配列を使います。
declare -a NODES=(
  "server"
  "client"
)

declare -A ROOTFS_TEMPLATE_BY_NODE=(
  ["server"]="${PROBLEM_DIR}/server.rootfs.base.ext4"
  ["client"]="${PROBLEM_DIR}/client.rootfs.base.ext4"
)

declare -A BASE_ROOTFS_BY_NODE=(
  ["server"]="/var/lib/hitsc-firecracker/rootfs/ubuntu-24.04-base.ext4"
  ["client"]="/var/lib/hitsc-firecracker/rootfs/ubuntu-24.04-base.ext4"
)

declare -A HOSTNAME_BY_NODE=(
  ["server"]="server"
  ["client"]="client"
)

require_root() {
  if [[ "${EUID}" -ne 0 ]]; then
    echo "${PROBLEM_ID} build needs root because it mounts and edits ext4 rootfs images" >&2
    echo "run: sudo hitsc problem build ${PROBLEM_ID}" >&2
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

require_under_problem_dir() {
  local path="$1"
  local resolved_problem_dir
  local resolved_parent
  resolved_problem_dir="$(readlink -f "${PROBLEM_DIR}")"
  resolved_parent="$(readlink -f "$(dirname "${path}")")"
  case "${resolved_parent}/" in
    "${resolved_problem_dir}/"*) ;;
    *)
      echo "refusing to write outside problem directory: ${path}" >&2
      exit 1
      ;;
  esac
}

copy_rootfs() {
  local src="$1"
  local dst="$2"

  if [[ ! -f "${src}" ]]; then
    echo "base rootfs is missing: ${src}" >&2
    exit 1
  fi

  if [[ -f "${dst}" && "${FORCE_REBUILD}" != "1" ]]; then
    echo "rootfs template already exists: ${dst}"
    return
  fi

  require_under_problem_dir "${dst}"
  rm -f "${dst}"
  cp --reflink=auto "${src}" "${dst}" 2>/dev/null || cp "${src}" "${dst}"
  echo "created rootfs template: ${dst}"
}

mount_image() {
  local image="$1"
  local mount_dir="$2"
  mkdir -p "${mount_dir}"
  mount -o loop "${image}" "${mount_dir}"
}

unmount_image() {
  local mount_dir="$1"
  if mountpoint -q "${mount_dir}"; then
    sync
    umount -R "${mount_dir}"
  fi
}

write_file() {
  local path="$1"
  shift
  install -D -m 0644 /dev/null "${path}"
  printf '%s\n' "$@" >"${path}"
}

enable_service_if_exists() {
  local root="$1"
  local unit="$2"
  if [[ -e "${root}/etc/systemd/system/${unit}" || -e "${root}/usr/lib/systemd/system/${unit}" || -e "${root}/lib/systemd/system/${unit}" ]]; then
    systemctl --root="${root}" enable "${unit}" >/dev/null
  fi
}

mounted_dirs=()

cleanup() {
  set +e
  for ((i=${#mounted_dirs[@]}-1; i>=0; i--)); do
    unmount_image "${mounted_dirs[$i]}"
    rmdir "${mounted_dirs[$i]}" 2>/dev/null || true
  done
}
trap cleanup EXIT

configure_node_rootfs() {
  local node="$1"
  local root="$2"

  write_file "${root}/etc/hostname" "${HOSTNAME_BY_NODE[${node}]}"
  enable_service_if_exists "${root}" systemd-networkd.service
  enable_service_if_exists "${root}" systemd-resolved.service
  enable_service_if_exists "${root}" ssh.service
  enable_service_if_exists "${root}" sshd.service
  enable_service_if_exists "${root}" serial-getty@ttyS0.service

  # nodeごとの壊し込み例:
  # case "${node}" in
  #   server)
  #     sed -i 's/listen 80;/listen 8080;/' "${root}/etc/nginx/sites-enabled/default"
  #     ;;
  #   client)
  #     write_file "${root}/etc/motd" "client node"
  #     ;;
  # esac
}

require_root
require_cmd cp install mount umount mountpoint readlink systemctl

for node in "${NODES[@]}"; do
  template="${ROOTFS_TEMPLATE_BY_NODE[${node}]}"
  base="${BASE_ROOTFS_BY_NODE[${node}]}"
  copy_rootfs "${base}" "${template}"

  if [[ -n "${MOUNT_DIR_BASE}" ]]; then
    mount_dir="${MOUNT_DIR_BASE}/${node}"
  else
    mount_dir="$(mktemp -d "/tmp/hitsc-${PROBLEM_ID}-${node}.XXXXXX")"
  fi
  mount_image "${template}" "${mount_dir}"
  mounted_dirs+=("${mount_dir}")

  configure_node_rootfs "${node}" "${mount_dir}"

  unmount_image "${mount_dir}"
  rmdir "${mount_dir}" 2>/dev/null || true
  unset "mounted_dirs[$((${#mounted_dirs[@]} - 1))]"
done

echo "built ${PROBLEM_ID}: ${NODES[*]}"
