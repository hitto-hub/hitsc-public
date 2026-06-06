#!/usr/bin/env bash
set -euo pipefail

# 単一rootfs問題向け scripts/build.sh テンプレート。
#
# 使い方:
#   1. このファイルを examples/problems/<problem-id>/scripts/build.sh にコピーする
#   2. problem ID、BASE_ROOTFS、必要なservice、inject処理を問題に合わせて編集する
#   3. chmod +x examples/problems/<problem-id>/scripts/build.sh
#   4. sudo hitsc problem build <problem-id>
#
# hitsc problem build は、このscriptに problem directory を第1引数として渡します。
# このscriptの責務は、VMを起動することではなく、ticket start / reset --hard
# でコピー元になる問題用rootfs templateを作ることです。

PROBLEM_ID="${PROBLEM_ID:-example-001}"
PROBLEM_DIR="${1:-$(cd "$(dirname "$0")/.." && pwd)}"
ROOTFS_TEMPLATE="${ROOTFS_TEMPLATE:-${PROBLEM_DIR}/rootfs.base.ext4}"
BASE_ROOTFS="${BASE_ROOTFS:-/var/lib/hitsc-firecracker/rootfs/ubuntu-24.04-base.ext4}"
HOSTNAME="${HOSTNAME:-${PROBLEM_ID}}"
MOUNT_DIR="${MOUNT_DIR:-}"
FORCE_REBUILD="${FORCE_REBUILD:-0}"

require_root() {
  if [[ "${EUID}" -ne 0 ]]; then
    echo "${PROBLEM_ID} build needs root because it mounts and edits an ext4 rootfs image" >&2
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
    cat >&2 <<EOF
base rootfs is missing: ${src}

Create a base rootfs first, or set BASE_ROOTFS and rerun:
  BASE_ROOTFS=/var/lib/hitsc-firecracker/rootfs/<base>.ext4 sudo hitsc problem build ${PROBLEM_ID}
EOF
    exit 1
  fi

  if [[ -f "${dst}" && "${FORCE_REBUILD}" != "1" ]]; then
    echo "rootfs template already exists: ${dst}"
    echo "set FORCE_REBUILD=1 to recreate it"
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

cleanup() {
  set +e
  if [[ -n "${MOUNT_DIR_EFFECTIVE:-}" ]]; then
    unmount_image "${MOUNT_DIR_EFFECTIVE}"
  fi
  if [[ -n "${TEMP_MOUNT_DIR:-}" ]]; then
    rmdir "${TEMP_MOUNT_DIR}" 2>/dev/null || true
  fi
}
trap cleanup EXIT

require_root
require_cmd cp install mount umount mountpoint readlink systemctl

copy_rootfs "${BASE_ROOTFS}" "${ROOTFS_TEMPLATE}"

if [[ -z "${MOUNT_DIR}" ]]; then
  TEMP_MOUNT_DIR="$(mktemp -d /tmp/hitsc-${PROBLEM_ID}-rootfs.XXXXXX)"
  MOUNT_DIR_EFFECTIVE="${TEMP_MOUNT_DIR}"
else
  MOUNT_DIR_EFFECTIVE="${MOUNT_DIR}"
fi

mount_image "${ROOTFS_TEMPLATE}" "${MOUNT_DIR_EFFECTIVE}"

# ここから問題用rootfsの変更を書く。
# guest側networkは ticket start / reset 時にもHITSCがproblem.yamlから注入します。
# build時点で固定しておきたい場合だけ /etc/systemd/network/*.network を書きます。
write_file "${MOUNT_DIR_EFFECTIVE}/etc/hostname" "${HOSTNAME}"

enable_service_if_exists "${MOUNT_DIR_EFFECTIVE}" systemd-networkd.service
enable_service_if_exists "${MOUNT_DIR_EFFECTIVE}" systemd-resolved.service
enable_service_if_exists "${MOUNT_DIR_EFFECTIVE}" ssh.service
enable_service_if_exists "${MOUNT_DIR_EFFECTIVE}" sshd.service
enable_service_if_exists "${MOUNT_DIR_EFFECTIVE}" serial-getty@ttyS0.service

# 問題ごとの壊し込みを別scriptに分ける場合。
if [[ -x "${PROBLEM_DIR}/scripts/inject-bug.sh" ]]; then
  "${PROBLEM_DIR}/scripts/inject-bug.sh" "${MOUNT_DIR_EFFECTIVE}"
fi

unmount_image "${MOUNT_DIR_EFFECTIVE}"
MOUNT_DIR_EFFECTIVE=""

echo "built ${PROBLEM_ID}: ${ROOTFS_TEMPLATE}"
