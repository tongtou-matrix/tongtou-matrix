#!/usr/bin/env bash
# Tongtou Matrix — 中文安装脚本 (macOS & Linux · 零运行时依赖 + SHA-256 强校验)
# 用法 1 (GitHub Releases): curl -fsSL https://tongtoumatrix.com/install-cn.sh | bash
# 用法 2 (阿里淘宝 npmmirror 镜像通道): npm install -g tongtou-matrix --registry=https://registry.npmmirror.com
set -euo pipefail

INSTALL_DIR="${TONGTOU_INSTALL_DIR:-$HOME/.local/bin}"
BASE_URL="${TONGTOU_CN_URL:-https://github.com/tongtou-matrix/tongtou-matrix/releases/latest/download}"
echo "也可单独使用 npm i -g tongtou-matrix --registry=https://registry.npmmirror.com（本脚本不会自动切换）"

OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
ARCH="$(uname -m)"
case "$ARCH" in
  x86_64|amd64) ARCH="amd64" ;;
  arm64|aarch64) ARCH="arm64" ;;
  *) echo "暂不支持该 CPU 架构: $ARCH" >&2; exit 1 ;;
esac
case "$OS" in
  darwin|linux) ;;
  *) echo "暂不支持该系统: $OS (Windows 请在 PowerShell 运行 install.ps1)" >&2; exit 1 ;;
esac

ARCHIVE="tongtou_${OS}_${ARCH}.tar.gz"
TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT
# Resolve redirects one hop at a time. curl -L would contact the next host
# before the installer can reject an obsolete mirror.
validate_url() {
  local url="$1" host port
  local pattern='^https://([A-Za-z0-9.-]+)(:([0-9]{1,5}))?(/[^[:space:]\\]*)?$'
  [[ "$url" =~ $pattern ]] || { echo "Invalid HTTPS download URL" >&2; return 1; }
  host="$(printf '%s' "${BASH_REMATCH[1]}" | tr '[:upper:]' '[:lower:]')"
  port="${BASH_REMATCH[3]:-443}"
  host="${host%.}"
  if [[ "$host" == dl.tongtoumatrix.com ]]; then
    echo "Download host retired. Remove the obsolete mirror override. 请移除旧镜像配置。" >&2
    return 1
  fi
  [[ "$host" =~ ^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*$ ]] &&
    (( 10#$port > 0 && 10#$port <= 65535 )) || { echo "Invalid HTTPS host or port" >&2; return 1; }
}

download() {
  local file="$1" url="$BASE_URL/$1" result hop
  for hop in 0 1 2 3 4 5; do
    validate_url "$url" || return 1
    result="$(curl -q -fgS --proto '=https' --connect-timeout 10 --max-time 60 \
      -w '%{http_code} %{redirect_url}' -o "$TMP_DIR/$file" "$url")" || return 1
    case "$result" in
      "200 "*) return 0 ;;
      30[12378]" "*)
        url="${result#* }"
        # Pin the checksum request to the same GitHub release as the archive.
        if [[ "$file" == "$ARCHIVE" && "$url" == https://github.com/*/releases/download/*/"$ARCHIVE" ]]; then
          BASE_URL="${url%/*}"
        fi ;;
      *) echo "Unexpected download response" >&2; return 1 ;;
    esac
  done
  echo "Too many download redirects" >&2
  return 1
}

[[ "$BASE_URL" != *'?'* && "$BASE_URL" != *'#'* ]] || { echo "Expected an HTTPS directory" >&2; exit 1; }
BASE_URL="${BASE_URL%/}"
download "$ARCHIVE"
download SHA256SUMS
EXPECTED="$(LC_ALL=C awk -v f="$ARCHIVE" '
  { sub(/\r$/, "") }
  $2 == f || $2 == "*" f {
    count++
    if (NF != 2 || length($1) != 64 || $1 ~ /[^0-9a-fA-F]/) bad = 1
    hash = tolower($1)
  }
  END { if (count != 1 || bad) exit 1; print hash }
' "$TMP_DIR/SHA256SUMS")" || {
  echo "Expected exactly one valid SHA256SUMS entry for $ARCHIVE" >&2
  exit 1
}
if command -v shasum >/dev/null 2>&1; then
  ACTUAL="$(shasum -a 256 "${TMP_DIR}/${ARCHIVE}" | awk '{print $1}')"
else
  ACTUAL="$(sha256sum "${TMP_DIR}/${ARCHIVE}" | awk '{print $1}')"
fi
if [[ "${ACTUAL}" != "${EXPECTED}" ]]; then
  echo "安全阻断: 安装包 SHA-256 指纹不匹配 (期望 ${EXPECTED}, 实际 ${ACTUAL})" >&2
  exit 1
fi
tar -xzf "${TMP_DIR}/${ARCHIVE}" -C "${TMP_DIR}"
mkdir -p "${INSTALL_DIR}"
install -m 0755 "${TMP_DIR}/tongtou" "${INSTALL_DIR}/tongtou"

echo "安装成功: ${INSTALL_DIR}/tongtou ($("${INSTALL_DIR}/tongtou" --version))"
if [[ ":${PATH}:" != *":${INSTALL_DIR}:"* ]]; then
  echo "提示: 请将 export PATH=\"${INSTALL_DIR}:\$PATH\" 加入 ~/.zshrc 或 ~/.bashrc"
fi
echo "立即体验: tongtou web --open  (可视化一窗三屏)  |  tongtou trio  (终端一窗三屏)  |  tongtou update  (同步升级)"
