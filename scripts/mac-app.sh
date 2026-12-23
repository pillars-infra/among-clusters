#!/usr/bin/env bash
# Builds Pillars.app and Pillars-VERSION.zip on a Mac, then opens the app once to check it.
# Needs Go and Apple's command line tools. Use: scripts/mac-app.sh VERSION FOLDER
# SIGN_IDENTITY names a Developer ID certificate; without it the app is signed for this Mac only.
set -euo pipefail
version=$1; mkdir -p "$2"; folder=$(cd "$2" && pwd)
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]] || { echo "Not a version: $version"; exit 1; }
cd "$(dirname "$0")/.."
app="$folder/Pillars.app"
[ ! -e "$app" ] || { echo "$app already exists"; exit 1; }
work=$(mktemp -d); trap 'rm -rf "$work"' EXIT
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
cp apps/macos/Pillars.icns "$app/Contents/Resources/"
flags="-s -w -X github.com/re8ch/among-clusters/internal/edgenode.Version=$version"
for arch in arm64 amd64; do
  CGO_ENABLED=0 GOOS=darwin GOARCH=$arch go build -trimpath -ldflags "$flags" -o "$work/node-$arch" ./cmd/node
done
for arch in arm64 x86_64; do
  xcrun swiftc -O -swift-version 5 -target "$arch-apple-macos13.0" -o "$work/app-$arch" apps/macos/Pillars.swift
done
lipo -create "$work"/node-* -output "$app/Contents/MacOS/among-node"
lipo -create "$work"/app-* -output "$app/Contents/MacOS/Pillars"
cat >"$app/Contents/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>org.amocls.pillars</string>
<key>CFBundleName</key><string>Pillars</string>
<key>CFBundleExecutable</key><string>Pillars</string>
<key>CFBundleIconFile</key><string>Pillars</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleShortVersionString</key><string>${version%%-*}</string>
<key>CFBundleVersion</key><string>${version%%-*}</string>
<key>PillarsVersion</key><string>$version</string>
<key>LSMinimumSystemVersion</key><string>13.0</string>
<key>NSHighResolutionCapable</key><true/>
<key>NSAppTransportSecurity</key><dict><key>NSAllowsLocalNetworking</key><true/></dict>
</dict></plist>
PLIST
plutil -lint "$app/Contents/Info.plist"
codesign --force --options runtime --sign "${SIGN_IDENTITY:--}" "$app/Contents/MacOS/among-node"
codesign --force --options runtime --sign "${SIGN_IDENTITY:--}" "$app"
codesign --verify --deep --strict "$app"

# A private folder, so the check never sees this Mac's own identity or shares.
mkdir "$work/check"
AMONG_NODE_HOME="$work/check/home" PILLARS_CHECK="$work/check" "$app/Contents/MacOS/Pillars" >"$work/check/said" &
check=$!
for _ in $(seq 60); do kill -0 $check 2>/dev/null || break; sleep 0.5; done
kill $check 2>/dev/null && { echo "The app did not finish its check"; exit 1; }
wait $check || { cat "$work/check/said"; exit 1; }
cat "$work/check/said"
cp "$work/check/panel.png" "$folder/panel.png"
if pgrep -f "$app/Contents/MacOS/among-node" >/dev/null; then echo "The program outlived the app"; exit 1; fi
ditto -c -k --keepParent "$app" "$folder/Pillars-$version.zip"
shasum -a 256 "$folder/Pillars-$version.zip"
