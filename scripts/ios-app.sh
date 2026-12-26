#!/usr/bin/env bash
# Builds Pillars for iPhone on a Mac with Xcode 16 or later.
#   scripts/ios-app.sh pictures FOLDER    runs it in a simulator with made-up computers, one picture per screen
#   scripts/ios-app.sh VERSION FOLDER     makes FOLDER/Pillars.ipa for TestFlight and the App Store
# The second needs SIGN_IDENTITY (the fingerprint of an Apple Distribution certificate) and
# IOS_PROFILE (an App Store provisioning profile for org.amocls.pillars). BUILD numbers each
# upload of the same version. MODEL names the simulated iPhone.
set -euo pipefail
export DEVELOPER_DIR=${DEVELOPER_DIR:-/Applications/Xcode.app/Contents/Developer}
what=$1; mkdir -p "$2"; folder=$(cd "$2" && pwd)
cd "$(dirname "$0")/../apps/ios"
work=$(mktemp -d); trap 'rm -rf "$work"' EXIT
build=(xcodebuild -quiet -project Pillars.xcodeproj -scheme Pillars -derivedDataPath "$work/derived")
id=org.amocls.pillars

if [ "$what" = pictures ]; then
  # A simulated iPhone of its own, removed at the end with its two gigabytes.
  model=$(xcrun simctl list devicetypes | sed -n "s/^${MODEL:-iPhone 1[0-9]} (\(.*\))\$/\1/p" | tail -1)
  [ -n "$model" ] || { echo "No such simulated iPhone"; exit 1; }
  "${build[@]}" -configuration Debug -destination "generic/platform=iOS Simulator" CODE_SIGNING_ALLOWED=NO build
  app="$work/derived/Build/Products/Debug-iphonesimulator/Pillars.app"
  phone=$(xcrun simctl create "Pillars pictures" "$model")
  trap 'xcrun simctl shutdown "$phone" 2>/dev/null; xcrun simctl delete "$phone"; rm -rf "$work"' EXIT
  xcrun simctl bootstatus "$phone" -b >/dev/null
  xcrun simctl install "$phone" "$app"
  shoot() { # language screen name
    SIMCTL_CHILD_PILLARS_SAMPLE=$2 xcrun simctl launch --terminate-running-process "$phone" $id -AppleLanguages "($1)" >/dev/null
    sleep 4
    # Without -q: grep would stop early, and the broken pipe would look like a failure.
    xcrun simctl spawn "$phone" launchctl list | grep "$id" >/dev/null || { echo "The app ended by itself: $3"; exit 1; }
    xcrun simctl io "$phone" screenshot "$folder/$3.png" 2>/dev/null
  }
  for language in zh-Hans zh-Hant en; do
    for screen in signed-out list computer; do shoot $language $screen "$language-$screen"; done
  done
  xcrun simctl ui "$phone" appearance dark
  for screen in signed-out list computer; do shoot en $screen "dark-$screen"; done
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
