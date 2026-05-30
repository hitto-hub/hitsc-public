#!/usr/bin/env bash
set -euo pipefail

PROBLEM_DIR="${1:-$(cd "$(dirname "$0")/.." && pwd)}"
ROOTFS_BUILDER="${ROOTFS_BUILDER:-$(cd "${PROBLEM_DIR}/../../.." && pwd)/tools/build-ubuntu-24.04-rootfs.sh}"
ROOTFS_TEMPLATE="${ROOTFS_TEMPLATE:-${PROBLEM_DIR}/rootfs.base.ext4}"
BASE_ROOTFS="${BASE_ROOTFS:-/var/lib/hitsc-firecracker/rootfs/ubuntu-24.04-base.ext4}"
GUEST_IP="${GUEST_IP:-172.16.10.2}"
HOST_IP="${HOST_IP:-172.16.10.1}"
PREFIX="${PREFIX:-30}"
DNS="${DNS:-1.1.1.1}"
MOUNT_DIR="${MOUNT_DIR:-}"

if [[ -f "${ROOTFS_TEMPLATE}" ]]; then
  echo "rootfs template already exists: ${ROOTFS_TEMPLATE}"
  exit 0
fi

if [[ ! -f "${BASE_ROOTFS}" ]]; then
  cat >&2 <<EOF
base rootfs is missing: ${BASE_ROOTFS}

Create it first:
  sudo "${ROOTFS_BUILDER}"

Or set BASE_ROOTFS=/path/to/ubuntu-24.04-base.ext4 and rerun:
  BASE_ROOTFS=/var/lib/hitsc-firecracker/rootfs/ubuntu-24.04-base.ext4 hitsc problem build nginx-001
EOF
  exit 1
fi

if [[ "${EUID}" -ne 0 ]]; then
  echo "nginx-001 build needs root because it mounts and edits the ext4 rootfs image" >&2
  echo "run: sudo hitsc problem build nginx-001" >&2
  exit 1
fi

cleanup() {
  set +e
  if [[ -n "${MOUNT_DIR_EFFECTIVE:-}" ]] && mountpoint -q "${MOUNT_DIR_EFFECTIVE}"; then
    umount -R "${MOUNT_DIR_EFFECTIVE}"
  fi
  if [[ -n "${TEMP_MOUNT_DIR:-}" ]]; then
    rmdir "${TEMP_MOUNT_DIR}" 2>/dev/null || true
  fi
}
trap cleanup EXIT

cp --reflink=auto "${BASE_ROOTFS}" "${ROOTFS_TEMPLATE}" 2>/dev/null || cp "${BASE_ROOTFS}" "${ROOTFS_TEMPLATE}"

if [[ -z "${MOUNT_DIR}" ]]; then
  TEMP_MOUNT_DIR="$(mktemp -d /tmp/hitsc-nginx-rootfs.XXXXXX)"
  MOUNT_DIR_EFFECTIVE="${TEMP_MOUNT_DIR}"
else
  mkdir -p "${MOUNT_DIR}"
  MOUNT_DIR_EFFECTIVE="${MOUNT_DIR}"
fi

mount -o loop "${ROOTFS_TEMPLATE}" "${MOUNT_DIR_EFFECTIVE}"

install -D -m 0644 /dev/null "${MOUNT_DIR_EFFECTIVE}/etc/systemd/network/20-eth0.network"
cat >"${MOUNT_DIR_EFFECTIVE}/etc/systemd/network/20-eth0.network" <<EOF
[Match]
Name=eth0

[Network]
Address=${GUEST_IP}/${PREFIX}
Gateway=${HOST_IP}
DNS=${DNS}
EOF

systemctl --root="${MOUNT_DIR_EFFECTIVE}" enable systemd-networkd.service >/dev/null
systemctl --root="${MOUNT_DIR_EFFECTIVE}" enable systemd-resolved.service >/dev/null
systemctl --root="${MOUNT_DIR_EFFECTIVE}" enable ssh.service >/dev/null
systemctl --root="${MOUNT_DIR_EFFECTIVE}" enable nginx.service >/dev/null
systemctl --root="${MOUNT_DIR_EFFECTIVE}" enable serial-getty@ttyS0.service >/dev/null

"${PROBLEM_DIR}/scripts/inject-bug.sh" "${MOUNT_DIR_EFFECTIVE}"

umount -R "${MOUNT_DIR_EFFECTIVE}"
MOUNT_DIR_EFFECTIVE=""

echo "created nginx-001 rootfs template: ${ROOTFS_TEMPLATE}"
echo "guest network: ${GUEST_IP}/${PREFIX} via ${HOST_IP}"
