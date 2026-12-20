#!/usr/bin/env bash
set -euo pipefail
unset CDPATH

fail() {
    printf 'Error: %s\n' "$*" >&2
    exit 1
}

usage='Usage: pack-npm-platforms.sh --dist-dir <dir> --out-dir <staging-dir>'
dist_dir=''
out_dir=''
while [[ $# -gt 0 ]]; do
    case "$1" in
        --dist-dir) dist_dir="${2:-}" ;;
        --out-dir) out_dir="${2:-}" ;;
        *) fail "$usage" ;;
    esac
    [[ -n "${2:-}" && "$2" != --* ]] || fail "$usage"
    shift 2
done
[[ -n "$dist_dir" && -n "$out_dir" ]] || fail "$usage"

repo_dir="$(cd -P "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)"
npm_dir="$repo_dir/packaging/npm"
dist_dir="$(cd -P -- "$dist_dir" && pwd -P)"

# Resolve existing symlinks even when the staging path has missing parents.
resolve_directory() {
    local directory="$1" parent name
    if [[ -d "$directory" ]]; then
        cd -P -- "$directory" && pwd -P
        return
    fi
    [[ ! -e "$directory" && ! -L "$directory" ]] || fail "Not a directory: $directory"
    name="$(basename -- "$directory")"
    [[ "$name" != '.' && "$name" != '..' ]] || fail "Invalid staging path: $directory"
    parent="$(resolve_directory "$(dirname -- "$directory")")" || return
    printf '%s/%s\n' "${parent%/}" "$name"
}

out_dir="$(resolve_directory "$out_dir")"
case "$out_dir/" in
    "$repo_dir/"*) fail "--out-dir must be outside the git worktree" ;;
esac
out_parent="$(dirname -- "$out_dir")"
existing_dir="$out_dir"
while [[ ! -d "$existing_dir" ]]; do
    existing_dir="$(dirname -- "$existing_dir")"
done
if git -C "$existing_dir" rev-parse --git-dir >/dev/null 2>&1; then
    fail "--out-dir must be outside the git worktree"
fi

platforms=(darwin-arm64 darwin-x64 linux-arm64 linux-x64 win32-arm64 win32-x64)
archive_name() {
    local os="${1%-*}" arch="${1##*-}" extension='tar.gz'
    if [[ "$arch" == x64 ]]; then arch=amd64; fi
    if [[ "$os" == win32 ]]; then
        os=windows
        extension=zip
    fi
    printf 'tongtou_%s_%s.%s\n' "$os" "$arch" "$extension"
}

verify_archives() (
    cd -- "$dist_dir"
    [[ -f SHA256SUMS ]] || fail "Missing SHA256SUMS in $dist_dir"
    local checksums platform archive matches
    checksums="$(<SHA256SUMS)"
    for platform in "${platforms[@]}"; do
        archive="$(archive_name "$platform")"
        matches="$(LC_ALL=C grep -Ec "^[[:xdigit:]]{64} [ *]${archive//./\\.}$" <<< "$checksums")" ||
            fail "Missing or invalid checksum for $archive"
        [[ "$matches" == 1 ]] || fail "Duplicate checksums for $archive"
    done
    [[ "$(wc -l <<< "$checksums")" -eq "${#platforms[@]}" ]] ||
        fail 'SHA256SUMS must contain exactly six platform checksums'
    if command -v shasum >/dev/null 2>&1; then
        shasum -a 256 -c <<< "$checksums"
    else
        sha256sum -c <<< "$checksums"
    fi
)
verify_archives

mkdir -p -- "$out_parent"
staging="$(mktemp -d "$out_parent/.tongtou-npm.XXXXXXXX")"
trap 'rm -rf -- "$staging"' EXIT

meta="$staging/tongtou-matrix"
mkdir -p -- "$meta/bin"
cp "$npm_dir"/{LICENSE,NOTICE,README.md,package.json} "$meta/"
install -m 0755 "$npm_dir/bin/tongtou.js" "$meta/bin/tongtou.js"

for platform in "${platforms[@]}"; do
    package="tongtou-matrix-$platform"
    child="$staging/$package"
    archive="$dist_dir/$(archive_name "$platform")"
    mkdir -p -- "$child/bin"
    cp "$npm_dir"/{LICENSE,NOTICE} "$npm_dir/packages/$package/package.json" "$child/"
    if [[ "$platform" == win32-* ]]; then
        unzip -p "$archive" tongtou.exe > "$child/bin/tongtou.exe"
    else
        tar -xOzf "$archive" tongtou > "$child/bin/tongtou"
        chmod 0755 "$child/bin/tongtou"
    fi
done

# Install the complete tree atomically. A nonempty staging destination is rejected.
node -e '
    try {
        require("node:fs").renameSync(process.argv[1], process.argv[2]);
    } catch (error) {
        console.error(`Unable to move packages to ${process.argv[2]}: ${error.code}`);
        process.exitCode = 1;
    }
' "$staging" "$out_dir"
trap - EXIT

printf 'Staged npm packages in %s\n' "$out_dir"
printf '%s\n' 'Publish order: publish 6 child packages first -> verify npmjs + npmmirror -> test meta-package under --tag next -> promote to latest'
