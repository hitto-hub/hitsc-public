#!/usr/bin/env bash
set -euo pipefail

BASHRC="${BASHRC:-${HOME}/.bashrc}"
MARKER_BEGIN="# >>> HITSC completion >>>"
MARKER_END="# <<< HITSC completion <<<"
OLD_MARKER_BEGIN="# >>> HITSC root wrapper completion >>>"
OLD_MARKER_END="# <<< HITSC root wrapper completion <<<"

touch "${BASHRC}"
if grep -Fq "${OLD_MARKER_BEGIN}" "${BASHRC}"; then
  tmp="$(mktemp)"
  awk -v begin="${OLD_MARKER_BEGIN}" -v end="${OLD_MARKER_END}" '
    $0 == begin { skip = 1; next }
    $0 == end { skip = 0; next }
    !skip { print }
  ' "${BASHRC}" >"${tmp}"
  cat "${tmp}" >"${BASHRC}"
  rm -f "${tmp}"
  echo "removed old hitsc-root completion block from ${BASHRC}"
fi

if grep -Fq "${MARKER_BEGIN}" "${BASHRC}"; then
  echo "completion block already exists in ${BASHRC}"
else
  cat >>"${BASHRC}" <<'EOF'

# >>> HITSC completion >>>
if command -v hitsc >/dev/null 2>&1; then
  source <(hitsc completion bash)
fi
# <<< HITSC completion <<<
EOF
  echo "added completion block to ${BASHRC}"
fi

echo "reload with: source ${BASHRC}"
