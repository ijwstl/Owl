#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT_DIR"

VERSION="${VERSION:-0.1.0}"
BINARY_PATH="${BINARY_PATH:-bin/owl}"
ICON_PNG="${ICON_PNG:-assets/owl-icon.png}"
SIGN_IDENTITY="${APPLE_SIGN_IDENTITY:--}"
OUT_DIR="${OUT_DIR:-dist}"

if [[ "$(uname -s)" != "Darwin" ]]; then
  echo "ERROR: macOS .app/.dmg packaging must run on macOS." >&2
  exit 1
fi

if [[ ! -f "$BINARY_PATH" ]]; then
  echo "ERROR: Binary not found at $BINARY_PATH. Run 'make build-desktop' first." >&2
  exit 1
fi

if [[ ! -f "$ICON_PNG" ]]; then
  echo "ERROR: Icon PNG not found at $ICON_PNG." >&2
  exit 1
fi

# Read appName and appId from brand.config.json (fallback to Owl / com.owl.desktop)
APP_NAME="$(python3 -c 'import json; d=json.load(open("brand.config.json")); print(d.get("appName") or "Owl")' 2>/dev/null || echo "Owl")"
APP_ID="$(python3 -c 'import json; d=json.load(open("brand.config.json")); print(d.get("appId") or "com.owl.desktop")' 2>/dev/null || echo "com.owl.desktop")"
ARCH="$(uname -m)"
if [[ "$ARCH" == "x86_64" ]]; then
  ARCH_LABEL="amd64"
else
  ARCH_LABEL="$ARCH"
fi

APP_BUNDLE="${OUT_DIR}/${APP_NAME}.app"
DMG_PATH="${OUT_DIR}/${APP_NAME}-${VERSION}-macos-${ARCH_LABEL}.dmg"
WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/owl-dmg.XXXXXX")"
trap 'rm -rf "$WORK_DIR"' EXIT

echo "==> Generating ${APP_NAME}.icns from ${ICON_PNG}..."
ICONSET_DIR="${WORK_DIR}/${APP_NAME}.iconset"
mkdir -p "$ICONSET_DIR"
for sz in 16 32 128 256 512; do
  sips -z "$sz" "$sz" "$ICON_PNG" --out "${ICONSET_DIR}/icon_${sz}x${sz}.png" >/dev/null
  double=$((sz * 2))
  sips -z "$double" "$double" "$ICON_PNG" --out "${ICONSET_DIR}/icon_${sz}x${sz}@2x.png" >/dev/null
done
ICNS_PATH="${WORK_DIR}/${APP_NAME}.icns"
iconutil -c icns "$ICONSET_DIR" -o "$ICNS_PATH"

echo "==> Assembling ${APP_BUNDLE}..."
mkdir -p "$OUT_DIR"
rm -rf "$APP_BUNDLE"
mkdir -p "${APP_BUNDLE}/Contents/MacOS" "${APP_BUNDLE}/Contents/Resources"

cp "$BINARY_PATH" "${APP_BUNDLE}/Contents/MacOS/${APP_NAME}"
chmod +x "${APP_BUNDLE}/Contents/MacOS/${APP_NAME}"
cp "$ICNS_PATH" "${APP_BUNDLE}/Contents/Resources/${APP_NAME}.icns"

sed \
  -e "s|__APP_NAME__|${APP_NAME}|g" \
  -e "s|__APP_ID__|${APP_ID}|g" \
  -e "s|__APP_VERSION__|${VERSION}|g" \
  packaging/macos/Info.plist.tmpl > "${APP_BUNDLE}/Contents/Info.plist"

echo "==> Signing ${APP_BUNDLE} (identity: ${SIGN_IDENTITY})..."
codesign --force --deep --sign "$SIGN_IDENTITY" "$APP_BUNDLE"

echo "==> Creating DMG image ${DMG_PATH}..."
STAGE_DIR="${WORK_DIR}/dmg-stage"
mkdir -p "$STAGE_DIR"
cp -R "$APP_BUNDLE" "${STAGE_DIR}/${APP_NAME}.app"
ln -s /Applications "${STAGE_DIR}/Applications"

rm -f "$DMG_PATH"
hdiutil create \
  -volname "${APP_NAME} ${VERSION}" \
  -srcfolder "$STAGE_DIR" \
  -ov \
  -format UDZO \
  "$DMG_PATH" >/dev/null

echo "==> Done!"
ls -lh "$DMG_PATH"
