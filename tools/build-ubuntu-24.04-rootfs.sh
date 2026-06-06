#!/usr/bin/env bash
set -euo pipefail

OUTPUT="${OUTPUT:-/var/lib/hitsc-firecracker/rootfs/ubuntu-24.04-base.ext4}"
SIZE="${SIZE:-2G}"
SUITE="${SUITE:-noble}"
MIRROR="${MIRROR:-http://archive.ubuntu.com/ubuntu}"
HOSTNAME="${HOSTNAME:-hitsc-ubuntu}"
ROOT_PASSWORD="${ROOT_PASSWORD:-hitsc}"
GUEST_IP="${GUEST_IP:-172.16.10.2}"
HOST_IP="${HOST_IP:-172.16.10.1}"
PREFIX="${PREFIX:-30}"
DNS="${DNS:-1.1.1.1}"
WORK_DIR="${WORK_DIR:-}"
KEEP_WORK="${KEEP_WORK:-0}"
CHECK_GPG="${CHECK_GPG:-1}"
ENABLE_REUNIQUE_WAIT="${ENABLE_REUNIQUE_WAIT:-0}"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
HITSC_REPO_DIR="${HITSC_REPO_DIR:-$(cd "${SCRIPT_DIR}/.." && pwd)}"

PACKAGES=(
  systemd
  systemd-sysv
  udev
  kmod
  dbus
  openssh-server
  iproute2
  iputils-ping
  curl
  ca-certificates
  bash-completion
  vim
  psmisc
  sudo
  rsyslog
  nginx
  systemd-resolved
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
On AlmaLinux/RHEL, debootstrap is commonly available from EPEL.
EOF
    exit 1
  fi
}

cleanup() {
  set +e
  if [[ -n "${MOUNT_DIR:-}" ]] && mountpoint -q "${MOUNT_DIR}"; then
    umount -R "${MOUNT_DIR}"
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

install_bash_completion_profile() {
  write_file "${ROOT_DIR}/etc/profile.d/hitsc-bash-completion.sh" \
    "# Enable bash completion for interactive HITSC guest shells." \
    "[ -n \"\${BASH_VERSION:-}\" ] || return 0" \
    "case \"\$-\" in" \
    "  *i*) ;;" \
    "  *) return 0 ;;" \
    "esac" \
    "" \
    "if [ -r /usr/share/bash-completion/bash_completion ]; then" \
    "  . /usr/share/bash-completion/bash_completion" \
    "elif [ -r /etc/bash_completion ]; then" \
    "  . /etc/bash_completion" \
    "fi"
}

require_root
require_cmd debootstrap mkfs.ext4 mount umount truncate chroot install sed

if [[ -e "${OUTPUT}" ]]; then
  echo "output already exists: ${OUTPUT}" >&2
  exit 1
fi

if [[ -z "${WORK_DIR}" ]]; then
  WORK_DIR_EFFECTIVE="$(mktemp -d /tmp/hitsc-ubuntu-rootfs.XXXXXX)"
else
  WORK_DIR_EFFECTIVE="${WORK_DIR}"
  mkdir -p "${WORK_DIR_EFFECTIVE}"
fi
MOUNT_DIR="${WORK_DIR_EFFECTIVE}/mnt"
ROOT_DIR="${MOUNT_DIR}"
trap cleanup EXIT

mkdir -p "$(dirname "${OUTPUT}")" "${MOUNT_DIR}"
truncate -s "${SIZE}" "${OUTPUT}"
mkfs.ext4 -F -L hitsc-rootfs "${OUTPUT}"
mount -o loop "${OUTPUT}" "${MOUNT_DIR}"

DEBOOTSTRAP_ARGS=(
  --arch amd64
  --variant=minbase
  --include="$(IFS=,; echo "${PACKAGES[*]}")"
)
if [[ "${CHECK_GPG}" == "0" ]]; then
  DEBOOTSTRAP_ARGS+=(--no-check-gpg)
fi

debootstrap "${DEBOOTSTRAP_ARGS[@]}" "${SUITE}" "${ROOT_DIR}" "${MIRROR}"

write_file "${ROOT_DIR}/etc/hostname" "${HOSTNAME}"
write_file "${ROOT_DIR}/etc/fstab" "/dev/vda / ext4 defaults 0 1"

write_file "${ROOT_DIR}/etc/systemd/network/20-eth0.network" \
  "[Match]" \
  "Name=eth0" \
  "" \
  "[Network]" \
  "Address=${GUEST_IP}/${PREFIX}" \
  "Gateway=${HOST_IP}" \
  "DNS=${DNS}"

ln -sfn /run/systemd/resolve/resolv.conf "${ROOT_DIR}/etc/resolv.conf"

echo "root:${ROOT_PASSWORD}" | chroot "${ROOT_DIR}" chpasswd

sed -i -E \
  -e 's/^#?PermitRootLogin .*/PermitRootLogin yes/' \
  -e 's/^#?PasswordAuthentication .*/PasswordAuthentication yes/' \
  -e 's/^#?PermitEmptyPasswords .*/PermitEmptyPasswords no/' \
  "${ROOT_DIR}/etc/ssh/sshd_config"
grep -q '^PermitEmptyPasswords ' "${ROOT_DIR}/etc/ssh/sshd_config" || \
  printf '\nPermitEmptyPasswords no\n' >>"${ROOT_DIR}/etc/ssh/sshd_config"

systemctl --root="${ROOT_DIR}" enable systemd-networkd.service >/dev/null
systemctl --root="${ROOT_DIR}" enable systemd-resolved.service >/dev/null
systemctl --root="${ROOT_DIR}" enable systemd-udevd.service >/dev/null 2>&1 || true
systemctl --root="${ROOT_DIR}" enable systemd-udevd-control.socket >/dev/null 2>&1 || true
systemctl --root="${ROOT_DIR}" enable systemd-udevd-kernel.socket >/dev/null 2>&1 || true
systemctl --root="${ROOT_DIR}" enable ssh.service >/dev/null
systemctl --root="${ROOT_DIR}" enable nginx.service >/dev/null
systemctl --root="${ROOT_DIR}" enable serial-getty@ttyS0.service >/dev/null
install_bash_completion_profile

if [[ "${ENABLE_REUNIQUE_WAIT}" == "1" ]]; then
  "${HITSC_REPO_DIR}/tools/install-reunique-wait-rootfs.sh" "${ROOT_DIR}"
fi

for unit in apt-daily.timer apt-daily-upgrade.timer apt-daily.service apt-daily-upgrade.service; do
  systemctl --root="${ROOT_DIR}" disable "${unit}" >/dev/null 2>&1 || true
  systemctl --root="${ROOT_DIR}" mask "${unit}" >/dev/null 2>&1 || true
done

rm -rf "${ROOT_DIR}/var/lib/apt/lists/"*
mkdir -p "${ROOT_DIR}/var/lib/apt/lists/partial"

sync
umount -R "${MOUNT_DIR}"
MOUNT_DIR=""

echo "created ${OUTPUT}"
echo "root password: ${ROOT_PASSWORD}"
echo "guest network: ${GUEST_IP}/${PREFIX} via ${HOST_IP}"
