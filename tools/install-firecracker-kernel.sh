#!/usr/bin/env bash
set -euo pipefail

DATA_DIR="${DATA_DIR:-/var/lib/hitsc-firecracker}"
FC_CI_VERSION="${FC_CI_VERSION:-v1.15}"
ARCH="${ARCH:-$(uname -m)}"
KERNEL_MAJOR="${KERNEL_MAJOR:-6.1}"
KERNELS_DIR="${KERNELS_DIR:-${DATA_DIR}/kernels}"
SYMLINK_NAME="${SYMLINK_NAME:-vmlinux-${KERNEL_MAJOR}-firecracker}"

if [[ "${ARCH}" != "x86_64" && "${ARCH}" != "aarch64" ]]; then
  echo "unsupported arch: ${ARCH}" >&2
  exit 1
fi

require_cmd() {
  local missing=0
  for cmd in "$@"; do
    if ! command -v "${cmd}" >/dev/null 2>&1; then
      echo "missing command: ${cmd}" >&2
      missing=1
    fi
  done
  if [[ "${missing}" != "0" ]]; then
    exit 1
  fi
}

require_cmd curl grep sort tail install file

mkdir -p "${KERNELS_DIR}"

prefix="firecracker-ci/${FC_CI_VERSION}/${ARCH}/vmlinux-${KERNEL_MAJOR}."
kernel_key="$(
  curl -fsSL "https://s3.amazonaws.com/spec.ccfc.min/?prefix=${prefix}&list-type=2" |
    grep -oP "(?<=<Key>)firecracker-ci/${FC_CI_VERSION}/${ARCH}/vmlinux-${KERNEL_MAJOR//./\\.}\\.[0-9]{1,3}(?=</Key>)" |
    sort -V |
    tail -1
)"

if [[ -z "${kernel_key}" ]]; then
  echo "no Firecracker CI kernel found for ${FC_CI_VERSION}/${ARCH}/${KERNEL_MAJOR}" >&2
  exit 1
fi

kernel_file="${kernel_key##*/}"
dest="${KERNELS_DIR}/${kernel_file}-firecracker"
tmp="$(mktemp /tmp/hitsc-kernel.XXXXXX)"
trap 'rm -f "${tmp}"' EXIT

echo "downloading ${kernel_key}"
curl -fL "https://s3.amazonaws.com/spec.ccfc.min/${kernel_key}" -o "${tmp}"
chmod 0644 "${tmp}"
install -m 0644 "${tmp}" "${dest}"
ln -sfn "${dest}" "${KERNELS_DIR}/${SYMLINK_NAME}"

echo "installed ${dest}"
echo "symlink ${KERNELS_DIR}/${SYMLINK_NAME} -> ${dest}"
file "${dest}"
