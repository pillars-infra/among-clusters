#!/usr/bin/env bash
# Builds Pillars.app and Pillars-VERSION.zip on a Mac, then opens the app once to check it.
# Needs Go and Apple's command line tools. Use: scripts/mac-app.sh VERSION FOLDER
# SIGN_IDENTITY names a Developer ID certificate; without it the app is signed for this Mac only.
# NOTARY_PROFILE names credentials saved with "xcrun notarytool store-credentials"; with it Apple
# checks the app, and other Macs open a downloaded copy without a warning.
# NOTARY_KEYCHAIN is the keychain file that holds them, if not the default one.
# STORE=1 builds for the Mac App Store: in the App Sandbox, without the zip. INSTALLER_IDENTITY and
# STORE_PROFILE (a provisioning profile) then make the package to upload. BUILD numbers each upload
# of the same version.
set -euo pipefail
[ -z "${STORE:-}" ] || export DEVELOPER_DIR=${DEVELOPER_DIR:-/Applications/Xcode.app/Contents/Developer}
version=$1; mkdir -p "$2"; folder=$(cd "$2" && pwd)
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]] || { echo "Not a version: $version"; exit 1; }
cd "$(dirname "$0")/.."
app="$folder/Pillars.app"
[ ! -e "$app" ] || { echo "$app already exists"; exit 1; }
work=$(mktemp -d); trap 'rm -rf "$work"' EXIT
# macOS ties a sandbox container to its first signer, so a trial gets a name of its own.
id=org.amocls.pillars; [ -z "${STORE:-}" ] || [ -n "${STORE_PROFILE:-}" ] || id=$id.trial
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
cp apps/macos/Pillars.icns "$app/Contents/Resources/"
name() { plutil -extract "names.app.$1" raw -o - apps/distribution.json; }
for language in en zh-Hans zh-Hant; do
  mkdir "$app/Contents/Resources/$language.lproj"
  printf '"CFBundleDisplayName" = "%s";\n"CFBundleName" = "%s";\n' "$(name $language)" "$(name $language)" >"$app/Contents/Resources/$language.lproj/InfoPlist.strings"
  plutil -lint "$app/Contents/Resources/$language.lproj/InfoPlist.strings"
done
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
<key>CFBundleIdentifier</key><string>$id</string>
<key>CFBundleName</key><string>Pillars</string>
<key>CFBundleDisplayName</key><string>Pillars</string>
<key>CFBundleDevelopmentRegion</key><string>en</string>
<key>LSHasLocalizedDisplayName</key><true/>
<key>CFBundleExecutable</key><string>Pillars</string>
<key>CFBundleIconFile</key><string>Pillars</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleShortVersionString</key><string>${version%%-*}</string>
<key>CFBundleVersion</key><string>${BUILD:-${version%%-*}}</string>
<key>PillarsVersion</key><string>$version</string>
<key>LSMinimumSystemVersion</key><string>13.0</string>
<key>NSHighResolutionCapable</key><true/>
<key>LSUIElement</key><true/>
<key>LSApplicationCategoryType</key><string>public.app-category.developer-tools</string>
</dict></plist>
PLIST
plutil -lint "$app/Contents/Info.plist"
stamp=--timestamp=none; [ -z "${SIGN_IDENTITY:-}" ] || stamp=--timestamp
tool=(-i $id.among-node) whole=()
if [ -n "${STORE:-}" ]; then
  tool+=(--entitlements apps/macos/store-tool.entitlements)
  cp apps/macos/store-app.entitlements "$work/app.entitlements"; whole=(--entitlements "$work/app.entitlements")
  if [ -n "${STORE_PROFILE:-}" ]; then
    # The store refuses files that only root can read (error 90255), so do not keep a private file mode.
    install -m 644 "$STORE_PROFILE" "$app/Contents/embedded.provisionprofile"
    team=$(security cms -D -i "$STORE_PROFILE" | plutil -extract TeamIdentifier.0 raw -)
    /usr/libexec/PlistBuddy -c "Add :com.apple.application-identifier string $team.$id" -c "Add :com.apple.developer.team-identifier string $team" "$work/app.entitlements"
  fi
fi
codesign --force --options runtime $stamp "${tool[@]}" --sign "${SIGN_IDENTITY:--}" "$app/Contents/MacOS/among-node"
codesign --force --options runtime $stamp ${whole[@]+"${whole[@]}"} --sign "${SIGN_IDENTITY:--}" "$app"
codesign --verify --deep --strict "$app"

if [ -n "${STORE:-}" ]; then
  # A trial's files are in its own container, so this never sees another copy's identity.
  if [ -z "${STORE_PROFILE:-}" ]; then
    PILLARS_CHECK=1 "$app/Contents/MacOS/Pillars" >"$work/said" &
    check=$!
    for _ in $(seq 60); do kill -0 $check 2>/dev/null || break; sleep 0.5; done
    kill $check 2>/dev/null && { echo "The app did not finish its check"; exit 1; }
    wait $check || { cat "$work/said"; exit 1; }
    cat "$work/said"
    grep -q "^sandbox: yes" "$work/said" || { echo "The app is not in the sandbox"; exit 1; }
  fi
  if [ -n "${INSTALLER_IDENTITY:-}" ]; then
    productbuild --component "$app" /Applications --sign "$INSTALLER_IDENTITY" "$folder/Pillars-$version.pkg"
    shasum -a 256 "$folder/Pillars-$version.pkg"
  fi
  exit
fi

# A private folder, so the check never sees this Mac's own identity or shares.
mkdir "$work/check"
cp apps/macos/sample.json "$work/check/"
AMONG_NODE_HOME="$work/check/home" PILLARS_CHECK="$work/check" "$app/Contents/MacOS/Pillars" >"$work/check/said" &
check=$!
for _ in $(seq 60); do kill -0 $check 2>/dev/null || break; sleep 0.5; done
kill $check 2>/dev/null && { echo "The app did not finish its check"; exit 1; }
wait $check || { cat "$work/check/said"; exit 1; }
cat "$work/check/said"
[ "$(ls "$work"/check/*.png | wc -l)" -eq 6 ] || { echo "The menu bar icons were not drawn"; exit 1; }
grep -q "Sign in\|用账户登录" "$work/check/said" || { echo "The menu does not offer to sign in"; exit 1; }
for words in "Open to everyone\|公开给所有人" "Copy the public address\|复制公开地址" "Cloud network\|云端网络" "Cluster trust\|集群信任"; do
  grep -q "$words" "$work/check/said" || { echo "The sample menu lacks: $words"; exit 1; }
done
if pgrep -f "$app/Contents/MacOS/among-node" >/dev/null; then echo "The program outlived the app"; exit 1; fi
if [ -n "${NOTARY_PROFILE:-}" ]; then
  ditto -c -k --keepParent "$app" "$work/check.zip"
  xcrun notarytool submit "$work/check.zip" --keychain-profile "$NOTARY_PROFILE" ${NOTARY_KEYCHAIN:+--keychain "$NOTARY_KEYCHAIN"} --wait | tee "$work/notary"
  grep -q "status: Accepted" "$work/notary" || { echo "Apple did not accept the app"; exit 1; }
  xcrun stapler staple "$app"
  spctl --assess --type execute --verbose "$app"
fi
ditto -c -k --keepParent "$app" "$folder/Pillars-$version.zip"
shasum -a 256 "$folder/Pillars-$version.zip"
