#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT_DIR"

VERSION="${VERSION:-0.1.0}"
BINARY_PATH="${BINARY_PATH:-bin/owl-windows-amd64.exe}"
ICON_PNG="${ICON_PNG:-assets/owl-icon.png}"
OUT_DIR="${OUT_DIR:-dist}"

if [[ ! -f "$BINARY_PATH" ]]; then
  echo "ERROR: Windows binary not found at $BINARY_PATH. Run 'make build-windows-desktop' first." >&2
  exit 1
fi

APP_NAME="$(python3 -c 'import json; d=json.load(open("brand.config.json")); print(d.get("appName") or "Owl")' 2>/dev/null || echo "Owl")"
mkdir -p "$OUT_DIR"

WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/owl-winpkg.XXXXXX")"
trap 'rm -rf "$WORK_DIR"' EXIT

ICO_PATH="${WORK_DIR}/owl.ico"
echo "==> Generating Windows icon ${ICO_PATH} from ${ICON_PNG}..."
python3 packaging/windows/make_ico.py "$ICON_PNG" "$ICO_PATH"

# Always build a portable ZIP bundle (works on any OS without extra dependencies)
PORTABLE_ZIP="${OUT_DIR}/${APP_NAME}-${VERSION}-windows-amd64-portable.zip"
PORTABLE_STAGE="${WORK_DIR}/${APP_NAME}"
mkdir -p "$PORTABLE_STAGE"
cp "$BINARY_PATH" "${PORTABLE_STAGE}/${APP_NAME}.exe"
cp LICENSE "${PORTABLE_STAGE}/LICENSE.txt"
rm -f "$PORTABLE_ZIP"
(cd "$WORK_DIR" && zip -qr "${ROOT_DIR}/${PORTABLE_ZIP}" "${APP_NAME}")
echo "==> Created portable bundle: ${PORTABLE_ZIP}"

# Build native NSIS Setup.exe if makensis is installed (macOS: brew install makensis; Linux: apt install nsis; Windows: choco/winget install NSIS)
MAKENSIS_BIN="$(command -v makensis || true)"
if [[ -z "$MAKENSIS_BIN" && -x /opt/homebrew/bin/makensis ]]; then
  MAKENSIS_BIN="/opt/homebrew/bin/makensis"
fi

if [[ -n "$MAKENSIS_BIN" ]]; then
  SETUP_EXE="${OUT_DIR}/${APP_NAME}-${VERSION}-windows-amd64-setup.exe"
  rm -f "$SETUP_EXE"
  echo "==> Building NSIS installer ${SETUP_EXE}..."
  "$MAKENSIS_BIN" \
    -DAPP_NAME="$APP_NAME" \
    -DAPP_VERSION="$VERSION" \
    -DAPP_EXE="${APP_NAME}.exe" \
    -DSRC_EXE="${ROOT_DIR}/${BINARY_PATH}" \
    -DICON_FILE="${ICO_PATH}" \
    -DOUT_FILE="${ROOT_DIR}/${SETUP_EXE}" \
    packaging/windows/installer.nsi
  ls -lh "$SETUP_EXE"
else
  echo ""
  echo "NOTE: 'makensis' (NSIS) not found — skipped Setup.exe installer generation."
  echo "      To build Windows Setup.exe directly on macOS, install NSIS once:"
  echo "        brew install makensis"
  echo "      Then re-run: make package-windows"
fi
