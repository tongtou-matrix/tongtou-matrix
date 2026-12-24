#!/bin/sh
# Probe user namespaces. Never disable the sandbox globally and never change kernel settings.
if command -v unshare >/dev/null 2>&1; then
  if ! unshare -Ur true; then
    echo "user namespace probe failed; continuing with the packaged entry" >&2
  fi
fi
# Directory of a path using only shell parameter expansion.
# A value with no slash resolves to ".". An empty prefix after the cut is "/".
dir_of() {
  case $1 in
    */*)
      _dir=${1%/*}
      if [ -z "$_dir" ]; then
        printf '%s\n' /
      else
        printf '%s\n' "$_dir"
      fi
      ;;
    *)
      printf '%s\n' .
      ;;
  esac
}
# Follow the symlink. A PATH link must still find .real beside the resolved file.
SOURCE=$0
while [ -L "$SOURCE" ]; do
  _parent=$(dir_of "$SOURCE") || exit 1
  LINKDIR=$(CDPATH= cd -- "$_parent" && pwd) || exit 1
  TARGET=$(readlink "$SOURCE") || exit 1
  case $TARGET in
    /*) SOURCE=$TARGET ;;
    *) SOURCE=$LINKDIR/$TARGET ;;
  esac
done
_parent=$(dir_of "$SOURCE") || exit 1
HERE=$(CDPATH= cd -- "$_parent" && pwd) || exit 1
exec "$HERE/tongtou-matrix.real" "$@"
