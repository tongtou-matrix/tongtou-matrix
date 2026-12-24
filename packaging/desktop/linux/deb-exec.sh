#!/bin/sh
# Probe user namespaces. Never disable the sandbox globally and never change kernel settings.
if command -v unshare >/dev/null 2>&1; then
  if ! unshare -Ur true; then
    echo "user namespace probe failed; continuing with the packaged entry" >&2
  fi
fi
# Follow the symlink. dirname of a PATH link would look for .real beside the link.
SOURCE=$0
while [ -L "$SOURCE" ]; do
  LINKDIR=$(CDPATH= cd -- "$(dirname "$SOURCE")" && pwd)
  TARGET=$(readlink "$SOURCE") || exit 1
  case $TARGET in
    /*) SOURCE=$TARGET ;;
    *) SOURCE=$LINKDIR/$TARGET ;;
  esac
done
HERE=$(CDPATH= cd -- "$(dirname "$SOURCE")" && pwd)
exec "$HERE/tongtou-matrix.real" "$@"
