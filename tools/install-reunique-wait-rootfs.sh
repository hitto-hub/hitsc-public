#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_DIR="${HITSC_REPO_DIR:-$(cd "${SCRIPT_DIR}/.." && pwd)}"
ROOT_DIR="${1:-}"

usage() {
  echo "usage: $0 <mounted-rootfs-dir>" >&2
}

if [[ -z "${ROOT_DIR}" ]]; then
  usage
  exit 1
fi

if [[ ! -d "${ROOT_DIR}" ]]; then
  echo "mounted rootfs dir does not exist: ${ROOT_DIR}" >&2
  exit 1
fi

if [[ ! -d "${ROOT_DIR}/etc/systemd/system" ]]; then
  echo "rootfs does not look systemd-based: ${ROOT_DIR}" >&2
  exit 1
fi

install -D -m 0755 \
  "${REPO_DIR}/tools/guest/hitsc-reunique-wait" \
  "${ROOT_DIR}/usr/local/sbin/hitsc-reunique-wait"

install -D -m 0644 \
  "${REPO_DIR}/tools/guest/hitsc-reunique-wait.service" \
  "${ROOT_DIR}/etc/systemd/system/hitsc-reunique-wait.service"

mkdir -p "${ROOT_DIR}/etc/systemd/system/multi-user.target.wants"
ln -sfn ../hitsc-reunique-wait.service \
  "${ROOT_DIR}/etc/systemd/system/multi-user.target.wants/hitsc-reunique-wait.service"

mkdir -p \
  "${ROOT_DIR}/var/lib/hitsc/reunique" \
  "${ROOT_DIR}/run/hitsc" \
  "${ROOT_DIR}/usr/local/lib/hitsc/reunique.d"

echo "installed hitsc-reunique-wait.service into ${ROOT_DIR}"
