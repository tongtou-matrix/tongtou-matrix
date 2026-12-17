#!/usr/bin/env bash
# Tongtou Matrix — Global One-Line Installer (macOS & Linux, Zero Dependencies)
# Usage: curl -fsSL https://tongtoumatrix.com/install.sh | bash
set -euo pipefail

REPO="${TONGTOU_REPO:-tongtou-matrix/tongtou-matrix}"
INSTALL_DIR="${TONGTOU_INSTALL_DIR:-$HOME/.local/bin}"
BASE_URL="${TONGTOU_BASE_URL:-https://github.com/${REPO}/releases/latest/download}"

OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
ARCH="$(uname -m)"
case "$ARCH" in
  x86_64|amd64) ARCH="amd64" ;;
  arm64|aarch64) ARCH="arm64" ;;
  *) echo "Unsupported CPU architecture: $ARCH" >&2; exit 1 ;;
esac
case "$OS" in
  darwin|linux) ;;
  *) echo "Unsupported OS: $OS (on Windows run scripts/install.ps1)" >&2; exit 1 ;;
esac

ARCHIVE="tongtou_${OS}_${ARCH}.tar.gz"
SUMS="SHA256SUMS"
TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

echo "Downloading Tongtou Matrix (${OS}/${ARCH}) from ${BASE_URL}..."
curl -fL --retry 3 --connect-timeout 10 -o "${TMP_DIR}/${ARCHIVE}" "${BASE_URL}/${ARCHIVE}"
curl -fL --retry 3 --connect-timeout 10 -o "${TMP_DIR}/${SUMS}" "${BASE_URL}/${SUMS}"

EXPECTED="$(awk -v f="${ARCHIVE}" '$2 == f || $2 == "*"f {print $1; exit}' "${TMP_DIR}/${SUMS}")"
if [[ -z "${EXPECTED}" ]]; then
  echo "Error: ${ARCHIVE} not found in SHA256SUMS" >&2
  exit 1
fi

if command -v shasum >/dev/null 2>&1; then
  ACTUAL="$(shasum -a 256 "${TMP_DIR}/${ARCHIVE}" | awk '{print $1}')"
else
  ACTUAL="$(sha256sum "${TMP_DIR}/${ARCHIVE}" | awk '{print $1}')"
fi
if [[ "${ACTUAL}" != "${EXPECTED}" ]]; then
  echo "Error: SHA-256 verification failed (expected ${EXPECTED}, got ${ACTUAL})" >&2
  exit 1
fi

tar -xzf "${TMP_DIR}/${ARCHIVE}" -C "${TMP_DIR}"
mkdir -p "${INSTALL_DIR}"
install -m 0755 "${TMP_DIR}/tongtou" "${INSTALL_DIR}/tongtou"

echo "Installed: ${INSTALL_DIR}/tongtou ($("${INSTALL_DIR}/tongtou" --version))"
if [[ ":${PATH}:" != *":${INSTALL_DIR}:"* ]]; then
  echo "Add to your shell profile: export PATH=\"${INSTALL_DIR}:\$PATH\""
fi
echo "Quick start: tongtou web --open   |   tongtou trio   |   tongtou update"
