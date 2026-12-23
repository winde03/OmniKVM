#!/bin/bash
# Create metadata only for the already-built and verified pair. Never read
# signing material from git, GitHub or either desktop app.
set -euo pipefail
cd "$(dirname "$0")/.."
version=$(plutil -extract CFBundleShortVersionString raw scripts/Info.plist)
out="dist/OmniKVM-$version"
key=${OMNIKVM_UPDATE_KEY:-.omnikvm-release/update.key}
export GOCACHE="${GOCACHE:-$PWD/build/cache}"
python3 scripts/release.py "$out"
stage=$(mktemp -d "$PWD/build/feed.XXXXXXXX")
trap 'rm -rf "$stage"' EXIT
go run ./cmd/update-sign -key "$key" -version "$version" -dir "$out" -out "$stage/OmniKVM-update.json"
(cd "$out" && shasum -a 256 OmniKVM.pkg OmniKVM.exe) > "$stage/SHA256SUMS.txt"
mkdir -p "$out-update"
mv "$stage/OmniKVM-update.json" "$stage/SHA256SUMS.txt" "$out-update/"
echo "v$version: upload both files in $out and both files in $out-update"
