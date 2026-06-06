#!/usr/bin/env bash
set -euo pipefail

BASHRC="${BASHRC:-${HOME}/.bashrc}"
MARKER_BEGIN="# >>> HITSC completion >>>"
MARKER_END="# <<< HITSC completion <<<"
OLD_MARKER_BEGIN="# >>> HITSC root wrapper completion >>>"
OLD_MARKER_END="# <<< HITSC root wrapper completion <<<"

touch "${BASHRC}"

tmp="$(mktemp)"
sed '/^# HITSC completion$/{
  N
  /^# HITSC completion\nsource <(hitsc completion bash)$/d
}' "${BASHRC}" | sed '/^complete -F _hitsc_completion hitsc-root$/d' >"${tmp}"
if ! cmp -s "${BASHRC}" "${tmp}"; then
  cat "${tmp}" >"${BASHRC}"
  echo "removed legacy unmarked completion lines from ${BASHRC}"
fi
rm -f "${tmp}"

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
  tmp="$(mktemp)"
  awk -v begin="${MARKER_BEGIN}" -v end="${MARKER_END}" '
    $0 == begin { skip = 1; next }
    $0 == end { skip = 0; next }
    !skip { print }
  ' "${BASHRC}" >"${tmp}"
  cat "${tmp}" >"${BASHRC}"
  rm -f "${tmp}"
  echo "replaced existing completion block in ${BASHRC}"
fi

cat >>"${BASHRC}" <<'EOF'

# >>> HITSC completion >>>
if command -v hitsc >/dev/null 2>&1; then
  source <(hitsc completion bash)
fi
# <<< HITSC completion <<<
EOF
echo "added completion block to ${BASHRC}"

echo "reload with: source ${BASHRC}"
