#!/usr/bin/env bash
# Zero-build static JS hygiene & checkJs type gate for web/*.js (zero runtime change).
set -euo pipefail

PINNED_TS_VERSION="5.9.3"
PINNED_TS_LABEL="Version ${PINNED_TS_VERSION}"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
TSCONFIG="$SCRIPT_DIR/tsconfig.web.json"

checked=0
for f in "$REPO_ROOT"/web/*.js "$REPO_ROOT"/packaging/npm/bin/tongtou.js; do
  if [ ! -f "$f" ]; then
    echo "missing expected tracked JS file: $f" >&2
    exit 1
  fi
  node --check "$f"
  checked=$((checked + 1))
done
if [ "$checked" -eq 0 ]; then
  echo "no tracked JS files checked" >&2
  exit 1
fi

tsc_first_version_line() {
  local bin="$1"
  local out
  if ! out="$("$bin" --version)"; then
    echo "tsc --version failed: $bin" >&2
    return 1
  fi
  out="${out%%$'\n'*}"
  out="${out%$'\r'}"
  printf '%s' "$out"
}

require_pinned_tsc() {
  local bin="$1"
  if [ ! -x "$bin" ]; then
    echo "TONGTOU_TSC_BIN is not executable: $bin" >&2
    exit 1
  fi
  local got
  got="$(tsc_first_version_line "$bin")" || exit 1
  if [ "$got" != "$PINNED_TS_LABEL" ]; then
    echo "tsc version mismatch: got '$got' want '$PINNED_TS_LABEL' ($bin)" >&2
    exit 1
  fi
}

run_tsc() {
  local bin="$1"
  "$bin" -p "$TSCONFIG"
}

if [ -n "${TONGTOU_TSC_BIN:-}" ]; then
  require_pinned_tsc "$TONGTOU_TSC_BIN"
  run_tsc "$TONGTOU_TSC_BIN"
elif command -v tsc >/dev/null 2>&1; then
  PATH_TSC="$(command -v tsc)"
  GOT_VER="$(tsc_first_version_line "$PATH_TSC" || true)"
  if [ "$GOT_VER" = "$PINNED_TS_LABEL" ]; then
    run_tsc "$PATH_TSC"
  else
    npx --yes -p "typescript@${PINNED_TS_VERSION}" tsc -p "$TSCONFIG"
  fi
else
  npx --yes -p "typescript@${PINNED_TS_VERSION}" tsc -p "$TSCONFIG"
fi

echo "check-web-js: PASS (node --check + tsc ${PINNED_TS_LABEL})"
