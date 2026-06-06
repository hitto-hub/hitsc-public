#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_DIR="${HITSC_REPO_DIR:-$(cd "${SCRIPT_DIR}/.." && pwd)}"

if [[ "${EUID}" -ne 0 ]]; then
  echo "run as root: sudo $0" >&2
  echo "This test creates network namespaces, veth devices, and iptables rules." >&2
  exit 1
fi

cd "${REPO_DIR}"
HITSC_RUN_NETNS_INTEGRATION=1 go test ./internal/network \
  -run TestPublishedPortRejectsCrossTicketNamespaceTraffic \
  -count=1 \
  -v
