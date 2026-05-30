#!/usr/bin/env bash
set -euo pipefail

PROBLEM_DIR="${1:-$(cd "$(dirname "$0")/.." && pwd)}"
ROOTFS_TEMPLATE="${ROOTFS_TEMPLATE:-${PROBLEM_DIR}/rootfs.base.ext4}"
BASE_ROOTFS="${BASE_ROOTFS:-/var/lib/hitsc-firecracker/rootfs/hello-rootfs.ext4}"

if [[ -f "${ROOTFS_TEMPLATE}" ]]; then
  echo "rootfs template already exists: ${ROOTFS_TEMPLATE}"
  exit 0
fi

if [[ ! -f "${BASE_ROOTFS}" ]]; then
  cat >&2 <<EOF
base rootfs is missing: ${BASE_ROOTFS}

Set BASE_ROOTFS=/path/to/quickstart-rootfs.ext4 and rerun:
  BASE_ROOTFS=/var/lib/hitsc-firecracker/rootfs/hello-rootfs.ext4 hitsc problem build smoke-001
EOF
  exit 1
fi

cp --reflink=auto "${BASE_ROOTFS}" "${ROOTFS_TEMPLATE}" 2>/dev/null || cp "${BASE_ROOTFS}" "${ROOTFS_TEMPLATE}"
echo "created ${ROOTFS_TEMPLATE}"
