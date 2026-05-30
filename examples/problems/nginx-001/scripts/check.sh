#!/usr/bin/env bash
set -euo pipefail

GUEST_IP="${1:?usage: check.sh <guest-ip>}"

curl -fsS --max-time 2 "http://${GUEST_IP}/" | grep -qi "welcome"

echo "nginx returns the expected HTTP response"
