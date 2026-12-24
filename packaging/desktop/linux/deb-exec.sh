#!/bin/sh
# Probe user namespaces. Never disable the sandbox globally and never change kernel settings.
if command -v unshare >/dev/null 2>&1; then
  if ! unshare -Ur true; then
    echo "user namespace probe failed; continuing with the packaged entry" >&2
  fi
fi
HERE=$(CDPATH= cd -- "$(dirname "$0")" && pwd)
exec "$HERE/tongtou-matrix.real" "$@"
