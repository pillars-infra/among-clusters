#!/usr/bin/env bash
# Builds Pillars for iPhone on a Mac with Xcode 16 or later.
#   scripts/ios-app.sh pictures FOLDER    runs it in a simulator with made-up computers, one picture per screen
#   scripts/ios-app.sh VERSION FOLDER     makes FOLDER/Pillars.ipa for TestFlight and the App Store
# The second needs SIGN_IDENTITY (the fingerprint of an Apple Distribution certificate) and
# IOS_PROFILE (an App Store provisioning profile for org.amocls.pillars). BUILD numbers each
# upload of the same version. SIMULATOR names the simulated iPhone, if not the first one found.
set -euo pipefail
export DEVELOPER_DIR=${DEVELOPER_DIR:-/Applications/Xcode.app/Contents/Developer}
what=$1; mkdir -p "$2"; folder=$(cd "$2" && pwd)
cd "$(dirname "$0")/../apps/ios"
work=$(mktemp -d); trap 'rm -rf "$work"' EXIT
build=(xcodebuild -quiet -project Pillars.xcodeproj -scheme Pillars -derivedDataPath "$work/derived")
id=org.amocls.pillars

if [ "$what" = pictures ]; then
  phone=${SIMULATOR:-$(xcrun simctl list devices available | sed -n 's/^ *iPhone.*(\([0-9A-F-]\{36\}\)).*/\1/p' | head -1)}
  [ -n "$phone" ] || { echo "No simulated iPhone; install an iOS runtime in Xcode"; exit 1; }
  "${build[@]}" -configuration Debug -destination "id=$phone" CODE_SIGNING_ALLOWED=NO build
  app="$work/derived/Build/Products/Debug-iphonesimulator/Pillars.app"
  # Only a simulator that this script started is shut down again.
  if ! xcrun simctl list devices booted | grep -q "$phone"; then
    xcrun simctl boot "$phone"; trap 'xcrun simctl shutdown "$phone"; rm -rf "$work"' EXIT
  fi
  xcrun simctl bootstatus "$phone" >/dev/null
  xcrun simctl install "$phone" "$app"
  for language in zh-Hans zh-Hant en; do
    for screen in signed-out list computer; do
      SIMCTL_CHILD_PILLARS_SAMPLE=$screen xcrun simctl launch --terminate-running-process "$phone" $id -AppleLanguages "($language)" >/dev/null
      sleep 4
      xcrun simctl spawn "$phone" launchctl list | grep -q "$id" || { echo "The app ended by itself: $language $screen"; exit 1; }
      xcrun simctl io "$phone" screenshot "$folder/$language-$screen.png" 2>/dev/null
    done
  done
  xcrun simctl terminate "$phone" $id
  ls "$folder"
  exit
fi

[[ "$what" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "Not a version for the store: $what"; exit 1; }
[ ! -e "$folder/Pillars.ipa" ] || { echo "$folder/Pillars.ipa already exists"; exit 1; }
security cms -D -i "$IOS_PROFILE" >"$work/profile.plist"
read_profile() { plutil -extract "$1" raw "$work/profile.plist"; }
team=$(read_profile TeamIdentifier.0) profile=$(read_profile Name) uuid=$(read_profile UUID)
[ "$(plutil -extract Entitlements.application-identifier raw "$work/profile.plist")" = "$team.$id" ] || { echo "The profile is for another app"; exit 1; }
store="$HOME/Library/Developer/Xcode/UserData/Provisioning Profiles"; mkdir -p "$store"
install -m 644 "$IOS_PROFILE" "$store/$uuid.mobileprovision"
"${build[@]}" -configuration Release -destination generic/platform=iOS -archivePath "$work/Pillars.xcarchive" \
  MARKETING_VERSION="$what" CURRENT_PROJECT_VERSION="${BUILD:-1}" CODE_SIGN_STYLE=Manual \
  DEVELOPMENT_TEAM="$team" CODE_SIGN_IDENTITY="$SIGN_IDENTITY" PROVISIONING_PROFILE_SPECIFIER="$profile" archive
cat >"$work/export.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>method</key><string>app-store-connect</string>
<key>destination</key><string>export</string>
<key>teamID</key><string>$team</string>
<key>signingStyle</key><string>manual</string>
<key>signingCertificate</key><string>$SIGN_IDENTITY</string>
<key>provisioningProfiles</key><dict><key>$id</key><string>$profile</string></dict>
<key>manageAppVersionAndBuildNumber</key><false/>
<key>uploadSymbols</key><true/>
</dict></plist>
PLIST
xcodebuild -quiet -exportArchive -archivePath "$work/Pillars.xcarchive" -exportPath "$work/out" -exportOptionsPlist "$work/export.plist"
unzip -q "$work/out/Pillars.ipa" -d "$work/look"
codesign --verify --strict "$work/look/Payload/Pillars.app"
if grep -q PILLARS_SAMPLE "$work/look/Payload/Pillars.app/Pillars"; then echo "The made-up computers must not be in a release"; exit 1; fi
plutil -p "$work/look/Payload/Pillars.app/Info.plist" | grep -E 'CFBundle(Identifier|ShortVersionString|Version)"'
mv "$work/out/Pillars.ipa" "$folder/"
shasum -a 256 "$folder/Pillars.ipa"
