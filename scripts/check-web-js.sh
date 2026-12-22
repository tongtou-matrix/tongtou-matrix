#!/usr/bin/env bash
# Zero-build static JS hygiene & checkJs type gate for web/*.js (zero runtime change).
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
TSCONFIG="$SCRIPT_DIR/tsconfig.web.json"

for f in "$REPO_ROOT"/web/*.js "$REPO_ROOT"/packaging/npm/bin/tongtou.js; do
  node --check "$f"
done

if [ -n "${TONGTOU_TSC_BIN:-}" ] && [ -x "$TONGTOU_TSC_BIN" ]; then
  "$TONGTOU_TSC_BIN" -p "$TSCONFIG"
elif command -v tsc >/dev/null 2>&1; then
  tsc -p "$TSCONFIG"
else
  npx --yes -p typescript@5 tsc -p "$TSCONFIG"
fi

echo "check-web-js: PASS (node --check + tsc checkJs)"
