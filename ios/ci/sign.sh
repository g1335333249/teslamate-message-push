#!/usr/bin/env bash
# Optional, manual Ad Hoc export. Do not upload an unencrypted provisioning profile to a public repository.
set -euo pipefail
umask 077
cd "$(dirname "$0")/.."
[[ "${GITHUB_ACTIONS:-}" = true && "$GITHUB_EVENT_NAME" = workflow_dispatch && "$GITHUB_REF" = refs/heads/main ]]
: "${IOS_P12_BASE64:?missing signing certificate}" "${IOS_P12_PASSWORD:?missing certificate password}"
: "${IOS_PROFILE_BASE64:?missing Ad Hoc profile}" "${IOS_ARCHIVE_PASSWORD:?missing artifact password}"
tmp="$(mktemp -d "$RUNNER_TEMP/sign.XXXXXXXX")"
keychain="$tmp/build.keychain-db"
profile=""
cleanup() {
    security delete-keychain "$keychain" >/dev/null 2>&1 || true
    if [[ -n "$profile" ]]; then rm -f "$profile"; fi
    rm -rf "$tmp"
}
trap cleanup EXIT

printf '%s' "$IOS_P12_BASE64" | base64 -D > "$tmp/id.p12"
printf '%s' "$IOS_PROFILE_BASE64" | base64 -D > "$tmp/device.mobileprovision"
unset IOS_P12_BASE64 IOS_PROFILE_BASE64
security cms -D -i "$tmp/device.mobileprovision" > "$tmp/profile.plist"
readfield() { /usr/libexec/PlistBuddy -c "Print :$1" "$tmp/profile.plist"; }
uuid=$(readfield UUID)
team=$(readfield TeamIdentifier:0)
app=$(readfield Entitlements:application-identifier)
bundle="${app#*.}"
[[ "$uuid" =~ ^[A-Fa-f0-9-]+$ && "$team" =~ ^[A-Z0-9]+$ && "$bundle" =~ ^[A-Za-z0-9.-]+$ ]] ||
    { echo "Use a profile with an explicit App ID."; exit 1; }
readfield ProvisionedDevices:0 >/dev/null || { echo "No registered devices in profile."; exit 1; }
[[ "$(readfield Entitlements:get-task-allow)" = false ]] || { echo "Use an Ad Hoc distribution profile."; exit 1; }
dir="$HOME/Library/Developer/Xcode/UserData/Provisioning Profiles"
mkdir -p "$dir"
profile="$dir/$uuid.mobileprovision"
cp "$tmp/device.mobileprovision" "$profile"
pass=$(openssl rand -hex 24)
security create-keychain -p "$pass" "$keychain"
security set-keychain-settings -lut 1200 "$keychain"
security unlock-keychain -p "$pass" "$keychain"
security import "$tmp/id.p12" -P "$IOS_P12_PASSWORD" -T /usr/bin/codesign -k "$keychain" >/dev/null
unset IOS_P12_PASSWORD
security set-key-partition-list -S apple-tool:,apple:,codesign: -s -k "$pass" "$keychain" >/dev/null
security list-keychains -d user -s "$keychain"
archivePass="$IOS_ARCHIVE_PASSWORD"
unset IOS_ARCHIVE_PASSWORD
xcodebuild -project Mile.xcodeproj -scheme Mile -derivedDataPath "$tmp/build" \
    -destination 'generic/platform=iOS' -configuration Release -quiet \
    CURRENT_PROJECT_VERSION="$GITHUB_RUN_NUMBER" PRODUCT_BUNDLE_IDENTIFIER="$bundle" \
    DEVELOPMENT_TEAM="$team" CODE_SIGN_STYLE=Manual CODE_SIGN_IDENTITY="Apple Distribution" \
    PROVISIONING_PROFILE_SPECIFIER="$uuid" build
mkdir -p "$tmp/Payload"
ditto "$tmp/build/Build/Products/Release-iphoneos/Mile.app" "$tmp/Payload/Mile.app"
codesign --verify --deep --strict "$tmp/Payload/Mile.app"
ditto -c -k --keepParent "$tmp/Payload" "$tmp/Mile.ipa"
( cd "$tmp" && 7zz a -t7z -mhe=on -p"$archivePass" "$RUNNER_TEMP/Mile-device.7z" Mile.ipa >/dev/null )
