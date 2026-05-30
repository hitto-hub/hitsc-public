#!/usr/bin/env bash
set -euo pipefail

ROOTFS_MOUNT="${1:?usage: inject-bug.sh <rootfs-mount>}"
TARGET="${ROOTFS_MOUNT}/etc/nginx/sites-available/default"

if [[ ! -f "${TARGET}" ]]; then
  echo "nginx default site not found: ${TARGET}" >&2
  exit 1
fi

sed -i '0,/listen 80 default_server;/s/listen 80 default_server;/listen 80 default_server/' "${TARGET}"
echo "injected nginx config syntax error into ${TARGET}"
