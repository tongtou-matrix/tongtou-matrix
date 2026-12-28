#!/usr/bin/env bash
# Tongtou Matrix — 国内高速直连一键安装脚本 (macOS & Linux · 零运行时依赖 + SHA-256 强校验)
# 用法 1 (独立二进制直连): curl -fsSL https://tongtoumatrix.com/install-cn.sh | bash
# 用法 2 (阿里淘宝 npmmirror 镜像通道): npm install -g tongtou-matrix --registry=https://registry.npmmirror.com
set -euo pipefail

INSTALL_DIR="${TONGTOU_INSTALL_DIR:-$HOME/.local/bin}"
CN_CDN="${TONGTOU_CN_URL:-https://dl.tongtoumatrix.com/releases/latest}"
NPM_MIRROR="https://registry.npmmirror.com"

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

echo "正在从国内高速镜像源下载 Tongtou Matrix (${OS}/${ARCH})..."
download_pair() {
  local source="$1"
  curl -fL --proto '=https' --proto-redir '=https' --retry 1 --connect-timeout 5 --max-time 15 -o "${TMP_DIR}/${ARCHIVE}" "${source}/${ARCHIVE}" &&
    curl -fL --proto '=https' --proto-redir '=https' --retry 1 --connect-timeout 5 --max-time 10 -o "${TMP_DIR}/SHA256SUMS" "${source}/SHA256SUMS"
}
if ! download_pair "$CN_CDN"; then
  if command -v npm >/dev/null 2>&1; then
    echo "直连 CDN 切换至阿里云 npmmirror 高速镜像通道..."
    npm install -g tongtou-matrix@latest --registry="${NPM_MIRROR}"
    echo "安装完成！直接输入 tongtou web --open 或 tongtou trio 即可启动。"
    exit 0
  fi
  echo "国内镜像不可达，正在从 GitHub Releases 下载并校验..."
  download_pair "https://github.com/tongtou-matrix/tongtou-matrix/releases/latest/download" || {
    echo "两个下载源均不可用。" >&2
    exit 1
  }
fi

EXPECTED="$(awk -v f="${ARCHIVE}" '$2 == f || $2 == "*"f {print $1}' "${TMP_DIR}/SHA256SUMS")"
if [[ ! "${EXPECTED}" =~ ^[0-9a-fA-F]{64}$ ]]; then
  echo "校验错误: SHA256SUMS 中未找到 ${ARCHIVE}" >&2
  exit 1
fi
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
