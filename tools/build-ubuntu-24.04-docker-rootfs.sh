#!/usr/bin/env bash
set -euo pipefail

BASE_ROOTFS="${BASE_ROOTFS:-/var/lib/hitsc-firecracker/rootfs/ubuntu-24.04-base.ext4}"
OUTPUT="${OUTPUT:-/var/lib/hitsc-firecracker/rootfs/ubuntu-24.04-docker-base.ext4}"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
HITSC_REPO_DIR="${HITSC_REPO_DIR:-$(cd "${SCRIPT_DIR}/.." && pwd)}"
SIZE="${SIZE:-6G}"
SUITE="${SUITE:-noble}"
MIRROR="${MIRROR:-http://archive.ubuntu.com/ubuntu}"
SECURITY_MIRROR="${SECURITY_MIRROR:-http://security.ubuntu.com/ubuntu}"
KEEP_WORK="${KEEP_WORK:-0}"
KEEP_OUTPUT_ON_FAILURE="${KEEP_OUTPUT_ON_FAILURE:-0}"

DOCKER_PACKAGES=(
  docker.io
  containerd
  runc
  iptables
  iptables-persistent
  nftables
  uidmap
)

require_root() {
  if [[ "${EUID}" -ne 0 ]]; then
    echo "run as root: sudo $0" >&2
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
    cat >&2 <<'EOF'

Install the missing tools first.
This script needs e2fsprogs, util-linux, chroot, and apt inside the Ubuntu rootfs.
EOF
    exit 1
  fi
}

cleanup() {
  local rc=$?
  set +e
  if [[ -n "${ROOT_DIR:-}" ]]; then
    for dir in dev sys proc; do
      if mountpoint -q "${ROOT_DIR}/${dir}"; then
        umount -R "${ROOT_DIR}/${dir}"
      fi
    done
  fi
  if [[ -n "${MOUNT_DIR:-}" ]] && mountpoint -q "${MOUNT_DIR}"; then
    umount -R "${MOUNT_DIR}"
  fi
  if [[ "${rc}" -ne 0 && "${OUTPUT_CREATED:-0}" == "1" && "${KEEP_OUTPUT_ON_FAILURE}" != "1" ]]; then
    rm -f "${OUTPUT}"
  fi
  if [[ -n "${WORK_DIR_EFFECTIVE:-}" && "${KEEP_WORK}" != "1" ]]; then
    rm -rf "${WORK_DIR_EFFECTIVE}"
  fi
}

write_file() {
  local path="$1"
  shift
  install -D -m 0644 /dev/null "${path}"
  printf '%s\n' "$@" >"${path}"
}

mount_chroot_fs() {
  mkdir -p "${ROOT_DIR}/proc" "${ROOT_DIR}/sys" "${ROOT_DIR}/dev"
  mount -t proc proc "${ROOT_DIR}/proc"
  mount --rbind /sys "${ROOT_DIR}/sys"
  mount --make-rslave "${ROOT_DIR}/sys"
  mount --rbind /dev "${ROOT_DIR}/dev"
  mount --make-rslave "${ROOT_DIR}/dev"
}

chroot_run() {
  chroot "${ROOT_DIR}" env DEBIAN_FRONTEND=noninteractive "$@"
}

require_root
require_cmd cp truncate e2fsck resize2fs mount umount mountpoint chroot install systemctl

if [[ ! -f "${BASE_ROOTFS}" ]]; then
  echo "base rootfs is missing: ${BASE_ROOTFS}" >&2
  echo "create it first: sudo \"${HITSC_REPO_DIR}/tools/build-ubuntu-24.04-rootfs.sh\"" >&2
  exit 1
fi

if [[ -e "${OUTPUT}" ]]; then
  echo "output already exists: ${OUTPUT}" >&2
  exit 1
fi

WORK_DIR_EFFECTIVE="$(mktemp -d /tmp/hitsc-ubuntu-docker-rootfs.XXXXXX)"
MOUNT_DIR="${WORK_DIR_EFFECTIVE}/mnt"
ROOT_DIR="${MOUNT_DIR}"
OUTPUT_CREATED=0
trap cleanup EXIT

mkdir -p "$(dirname "${OUTPUT}")" "${MOUNT_DIR}"
cp --reflink=auto "${BASE_ROOTFS}" "${OUTPUT}" 2>/dev/null || cp "${BASE_ROOTFS}" "${OUTPUT}"
OUTPUT_CREATED=1
truncate -s "${SIZE}" "${OUTPUT}"
e2fsck -fy "${OUTPUT}" >/dev/null
resize2fs "${OUTPUT}" >/dev/null

mount -o loop "${OUTPUT}" "${MOUNT_DIR}"

write_file "${ROOT_DIR}/etc/apt/sources.list" \
  "deb ${MIRROR} ${SUITE} main universe" \
  "deb ${MIRROR} ${SUITE}-updates main universe" \
  "deb ${SECURITY_MIRROR} ${SUITE}-security main universe"

rm -f "${ROOT_DIR}/etc/resolv.conf"
if [[ -s /etc/resolv.conf ]]; then
  cp /etc/resolv.conf "${ROOT_DIR}/etc/resolv.conf"
else
  write_file "${ROOT_DIR}/etc/resolv.conf" "nameserver 1.1.1.1"
fi

install -D -m 0755 /dev/null "${ROOT_DIR}/usr/sbin/policy-rc.d"
cat >"${ROOT_DIR}/usr/sbin/policy-rc.d" <<'EOF'
#!/bin/sh
exit 101
EOF

mount_chroot_fs
chroot_run apt-get update
chroot_run apt-get install -y --no-install-recommends "${DOCKER_PACKAGES[@]}"
chroot_run apt-get clean

# The Firecracker CI kernel used by HITSC currently does not expose nf_tables
# or the legacy raw table. Use iptables-legacy so dockerd can initialize, and
# disable Docker 29's direct-access filtering path that requires the raw table.
for alternative in iptables ip6tables; do
  if [[ -x "${ROOT_DIR}/usr/sbin/${alternative}-legacy" ]]; then
    chroot_run update-alternatives --set "${alternative}" "/usr/sbin/${alternative}-legacy"
  fi
done

rm -f "${ROOT_DIR}/usr/sbin/policy-rc.d"
rm -rf "${ROOT_DIR}/var/lib/apt/lists/"*
mkdir -p "${ROOT_DIR}/var/lib/apt/lists/partial"

mkdir -p "${ROOT_DIR}/etc/docker"
write_file "${ROOT_DIR}/etc/docker/daemon.json" \
  "{" \
  "  \"log-driver\": \"json-file\"," \
  "  \"log-opts\": {" \
  "    \"max-size\": \"10m\"," \
  "    \"max-file\": \"3\"" \
  "  }," \
  "  \"allow-direct-routing\": true" \
  "}"

systemctl --root="${ROOT_DIR}" enable containerd.service >/dev/null
systemctl --root="${ROOT_DIR}" enable docker.service >/dev/null
systemctl --root="${ROOT_DIR}" enable ssh.service >/dev/null
systemctl --root="${ROOT_DIR}" enable systemd-networkd.service >/dev/null
systemctl --root="${ROOT_DIR}" enable systemd-resolved.service >/dev/null
systemctl --root="${ROOT_DIR}" enable systemd-udevd.service >/dev/null 2>&1 || true
systemctl --root="${ROOT_DIR}" enable serial-getty@ttyS0.service >/dev/null

rm -f "${ROOT_DIR}/etc/resolv.conf"
ln -sfn /run/systemd/resolve/resolv.conf "${ROOT_DIR}/etc/resolv.conf"

sync
umount -R "${ROOT_DIR}/dev"
umount -R "${ROOT_DIR}/sys"
umount -R "${ROOT_DIR}/proc"
umount -R "${MOUNT_DIR}"
MOUNT_DIR=""
ROOT_DIR=""

echo "created ${OUTPUT}"
echo "base rootfs: ${BASE_ROOTFS}"
echo "size: ${SIZE}"
