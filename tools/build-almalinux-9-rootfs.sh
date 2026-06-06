#!/usr/bin/env bash
set -euo pipefail

OUTPUT="${OUTPUT:-/var/lib/hitsc-firecracker/rootfs/almalinux-9-base.ext4}"
SIZE="${SIZE:-3G}"
RELEASEVER="${RELEASEVER:-9}"
HOSTNAME="${HOSTNAME:-hitsc-almalinux}"
ROOT_PASSWORD="${ROOT_PASSWORD:-hitsc}"
GUEST_IP="${GUEST_IP:-172.16.10.2}"
HOST_IP="${HOST_IP:-172.16.10.1}"
PREFIX="${PREFIX:-30}"
DNS="${DNS:-1.1.1.1}"
WORK_DIR="${WORK_DIR:-}"
KEEP_WORK="${KEEP_WORK:-0}"
KEEP_OUTPUT_ON_FAILURE="${KEEP_OUTPUT_ON_FAILURE:-0}"
CHECK_GPG="${CHECK_GPG:-1}"
ENABLE_REUNIQUE_WAIT="${ENABLE_REUNIQUE_WAIT:-0}"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
HITSC_REPO_DIR="${HITSC_REPO_DIR:-$(cd "${SCRIPT_DIR}/.." && pwd)}"

PACKAGES=(
  bash
  coreutils
  systemd
  systemd-udev
  systemd-networkd
  systemd-resolved
  dbus
  kmod
  openssh-server
  iproute
  iputils
  procps-ng
  curl
  ca-certificates
  bash-completion
  vim-minimal
  psmisc
  sudo
  rsyslog
  nginx
  shadow-utils
  passwd
  dnf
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
On AlmaLinux/RHEL, dnf, e2fsprogs, util-linux, and systemd are required.
The systemd-networkd package is commonly available from EPEL on AlmaLinux 9.
EOF
    exit 1
  fi
}

cleanup() {
  local rc=$?
  set +e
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

dnf_installroot() {
  local args=(
    --installroot="${ROOT_DIR}"
    --releasever="${RELEASEVER}"
    --setopt=install_weak_deps=False
    --setopt=tsflags=nodocs
    -y
  )
  if [[ "${CHECK_GPG}" == "0" ]]; then
    args+=(--nogpgcheck)
  fi
  dnf "${args[@]}" "$@"
}

set_root_password() {
  local hash tmp

  if [[ ! -f "${ROOT_DIR}/etc/passwd" ]]; then
    echo "missing ${ROOT_DIR}/etc/passwd after dnf install" >&2
    exit 1
  fi
  if [[ ! -f "${ROOT_DIR}/etc/shadow" ]]; then
    echo "missing ${ROOT_DIR}/etc/shadow after dnf install" >&2
    exit 1
  fi

  hash="$(printf '%s\n' "${ROOT_PASSWORD}" | openssl passwd -6 -stdin)"
  tmp="$(mktemp "${ROOT_DIR}/etc/shadow.XXXXXX")"
  chmod --reference="${ROOT_DIR}/etc/shadow" "${tmp}"
  chown --reference="${ROOT_DIR}/etc/shadow" "${tmp}"

  awk -F: -v OFS=: -v hash="${hash}" '
    $1 == "root" { $2 = hash; found = 1 }
    { print }
    END { if (!found) exit 1 }
  ' "${ROOT_DIR}/etc/shadow" >"${tmp}" || {
    rm -f "${tmp}"
    echo "root account not found in ${ROOT_DIR}/etc/shadow" >&2
    exit 1
  }
  mv "${tmp}" "${ROOT_DIR}/etc/shadow"
}

require_root
require_cmd dnf mkfs.ext4 mount umount truncate install systemctl sed rm openssl awk chmod chown

if [[ -e "${OUTPUT}" ]]; then
  echo "output already exists: ${OUTPUT}" >&2
  exit 1
fi

if [[ -z "${WORK_DIR}" ]]; then
  WORK_DIR_EFFECTIVE="$(mktemp -d /tmp/hitsc-almalinux-rootfs.XXXXXX)"
else
  WORK_DIR_EFFECTIVE="${WORK_DIR}"
  mkdir -p "${WORK_DIR_EFFECTIVE}"
fi
MOUNT_DIR="${WORK_DIR_EFFECTIVE}/mnt"
ROOT_DIR="${MOUNT_DIR}"
OUTPUT_CREATED=0
trap cleanup EXIT

mkdir -p "$(dirname "${OUTPUT}")" "${MOUNT_DIR}"
truncate -s "${SIZE}" "${OUTPUT}"
OUTPUT_CREATED=1
mkfs.ext4 -F -L hitsc-rootfs "${OUTPUT}"
mount -o loop "${OUTPUT}" "${MOUNT_DIR}"

dnf_installroot install "${PACKAGES[@]}"

write_file "${ROOT_DIR}/etc/hostname" "${HOSTNAME}"
write_file "${ROOT_DIR}/etc/fstab" "/dev/vda / ext4 defaults 0 1"
write_file "${ROOT_DIR}/etc/locale.conf" "LANG=C.UTF-8"

write_file "${ROOT_DIR}/etc/systemd/network/20-eth0.network" \
  "[Match]" \
  "Name=eth0" \
  "" \
  "[Network]" \
  "Address=${GUEST_IP}/${PREFIX}" \
  "Gateway=${HOST_IP}" \
  "DNS=${DNS}"

rm -f "${ROOT_DIR}/etc/resolv.conf"
ln -sfn /run/systemd/resolve/resolv.conf "${ROOT_DIR}/etc/resolv.conf"

install -D -m 0644 /dev/null "${ROOT_DIR}/etc/ssh/sshd_config.d/99-hitsc.conf"
cat >"${ROOT_DIR}/etc/ssh/sshd_config.d/99-hitsc.conf" <<'EOF'
PermitRootLogin yes
PasswordAuthentication yes
PermitEmptyPasswords no
EOF

if [[ -f "${ROOT_DIR}/etc/selinux/config" ]]; then
  sed -i -E 's/^SELINUX=.*/SELINUX=disabled/' "${ROOT_DIR}/etc/selinux/config"
else
  write_file "${ROOT_DIR}/etc/selinux/config" \
    "SELINUX=disabled" \
    "SELINUXTYPE=targeted"
fi

set_root_password

: >"${ROOT_DIR}/etc/machine-id"
rm -f "${ROOT_DIR}"/etc/ssh/ssh_host_*_key "${ROOT_DIR}"/etc/ssh/ssh_host_*_key.pub
mkdir -p "${ROOT_DIR}/var/log/journal"

systemctl --root="${ROOT_DIR}" enable systemd-networkd.service >/dev/null
systemctl --root="${ROOT_DIR}" enable systemd-resolved.service >/dev/null
systemctl --root="${ROOT_DIR}" enable dbus-broker.service >/dev/null 2>&1 || \
  systemctl --root="${ROOT_DIR}" enable dbus.service >/dev/null 2>&1 || true
systemctl --root="${ROOT_DIR}" enable systemd-udevd.service >/dev/null 2>&1 || true
systemctl --root="${ROOT_DIR}" enable systemd-udevd-control.socket >/dev/null 2>&1 || true
systemctl --root="${ROOT_DIR}" enable systemd-udevd-kernel.socket >/dev/null 2>&1 || true
systemctl --root="${ROOT_DIR}" enable sshd.service >/dev/null
systemctl --root="${ROOT_DIR}" enable nginx.service >/dev/null
systemctl --root="${ROOT_DIR}" enable rsyslog.service >/dev/null
systemctl --root="${ROOT_DIR}" enable serial-getty@ttyS0.service >/dev/null
install_bash_completion_profile

if [[ "${ENABLE_REUNIQUE_WAIT}" == "1" ]]; then
  "${HITSC_REPO_DIR}/tools/install-reunique-wait-rootfs.sh" "${ROOT_DIR}"
fi

for unit in dnf-makecache.timer dnf-makecache.service; do
  systemctl --root="${ROOT_DIR}" disable "${unit}" >/dev/null 2>&1 || true
  systemctl --root="${ROOT_DIR}" mask "${unit}" >/dev/null 2>&1 || true
done

dnf_installroot clean all >/dev/null
rm -rf "${ROOT_DIR}/var/cache/dnf" "${ROOT_DIR}/var/tmp/"*

sync
umount -R "${MOUNT_DIR}"
MOUNT_DIR=""

echo "created ${OUTPUT}"
echo "root password: ${ROOT_PASSWORD}"
echo "guest network: ${GUEST_IP}/${PREFIX} via ${HOST_IP}"
