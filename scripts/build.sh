#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."
version=$(plutil -extract CFBundleShortVersionString raw scripts/Info.plist)
out="dist/OmniKVM-$version"
mkdir -p build/OmniKVM.iconset "$out"
export GOCACHE="${GOCACHE:-$PWD/build/cache}"
swiftc -module-cache-path "$PWD/build/swift-cache" scripts/icon.swift -o build/icon
build/icon

mac() (
  export MACOSX_DEPLOYMENT_TARGET=12.0
  export CGO_CFLAGS="-O2 -g -mmacosx-version-min=12.0"
  export CGO_LDFLAGS="-O2 -g -mmacosx-version-min=12.0"
  local dir app
  dir=$(mktemp -d "$PWD/build/installer.XXXXXXXX")
  trap 'rm -rf "$dir"' EXIT
  app="$dir/root/OmniKVM.app"
  mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
  python3 scripts/icns.py
  plutil -lint scripts/Info.plist
  cp scripts/Info.plist "$app/Contents/"
  cp build/OmniKVM.icns "$app/Contents/Resources/"
  for arch in arm64 amd64; do
    echo "Building macOS $arch..."
    CGO_ENABLED=1 GOOS=darwin GOARCH="$arch" go build -trimpath -ldflags="-s -w -X omnikvm/internal/update.Version=$version" -o "$dir/omni-$arch" .
  done
  lipo -create "$dir/omni-arm64" "$dir/omni-amd64" -output "$app/Contents/MacOS/OmniKVM"
  if [[ -z "${MAC_SIGN_IDENTITY+x}" ]]; then
    echo '警告：未指定 MAC_SIGN_IDENTITY，应用将使用临时签名。更新到其他构建后，macOS 可能要求重新授权。' >&2
    codesign --force --sign - --timestamp=none "$app"
  elif [[ -z "${MAC_SIGN_IDENTITY//[[:space:]]/}" || "$MAC_SIGN_IDENTITY" == "-" ]]; then
    echo 'MAC_SIGN_IDENTITY 必须指定有效的应用签名证书名称或指纹。' >&2
    exit 1
  else
    codesign --force --sign "$MAC_SIGN_IDENTITY" "$app"
  fi
  codesign --verify --strict --verbose=2 --all-architectures "$app"
  local archs
  archs="$(lipo -archs "$app/Contents/MacOS/OmniKVM")"
  [[ "$archs" == *arm64* && "$archs" == *x86_64* ]]
  pkgbuild --root "$dir/root" --identifier cn.omnikvm.desktop.installer --install-location /Applications \
    --version "$version" --ownership recommended "$dir/OmniKVM-component.pkg"
  productbuild --synthesize --package "$dir/OmniKVM-component.pkg" "$dir/Distribution.xml"
  python3 - "$dir/Distribution.xml" <<'PY'
import sys
from xml.etree import ElementTree as ET
tree = ET.parse(sys.argv[1])
title = ET.Element("title")
title.text = 'OmniKVM'
tree.getroot().insert(0, title)
tree.getroot().find('options').set('hostArchitectures','x86_64,arm64')
tree.write(sys.argv[1], encoding="utf-8", xml_declaration=True)
PY
  productbuild --distribution "$dir/Distribution.xml" --package-path "$dir" "$dir/OmniKVM.pkg"
  pkgutil --expand-full "$dir/OmniKVM.pkg" "$dir/expanded"
  local payload="$dir/expanded/OmniKVM-component.pkg/Payload/OmniKVM.app"
  codesign --verify --strict --all-architectures --verbose=2 "$payload"
  cmp "$app/Contents/MacOS/OmniKVM" "$payload/Contents/MacOS/OmniKVM"
  mv "$dir/OmniKVM.pkg" "$out/OmniKVM.pkg"
)

win() (
  export GOOS=windows GOARCH=amd64 CGO_ENABLED=0
  local syso="omni_windows_amd64.syso"
  echo "Building Windows x64 portable..."
  trap 'rm -f "$syso"' EXIT
  python3 scripts/winres.py amd64 build/OmniKVM.iconset "$syso"
  go build -trimpath -ldflags="-s -w -X omnikvm/internal/update.Version=$version -H=windowsgui" -o "$out/OmniKVM.exe" .
)

case "${1:-all}" in
 mac) mac;;
 win) win;;
 all) mac;win;python3 scripts/release.py "$out";;
 *) echo "Usage: scripts/build.sh [mac|win|all]" >&2;exit 1;;
esac
