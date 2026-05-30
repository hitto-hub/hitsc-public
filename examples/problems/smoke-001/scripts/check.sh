#!/usr/bin/env bash
set -euo pipefail

GUEST_IP="${1:?usage: check.sh <guest-ip>}"

ping -c 1 -W 1 "${GUEST_IP}" >/dev/null
timeout 2 bash -c "cat < /dev/null > /dev/tcp/${GUEST_IP}/22"

echo "PASS: guest is reachable and SSH port is open"
