#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
[[ "${GITHUB_ACTIONS:-}" = true ]] || { echo "Run through GitHub Actions"; exit 1; }
mkdir -p dist/screens
xcodebuild -version
swift ci/icon.swift
xcodegen generate
device="$(xcrun simctl list devices available -j | python3 -c '
import json,sys
devices=json.load(sys.stdin)["devices"]
for runtime in sorted(devices,reverse=True):
    if "iOS-" not in runtime: continue
    phones=[p for p in devices[runtime] if p["name"].startswith("iPhone")]
    if phones:
        print(min(phones,key=lambda x: (x["name"]!="iPhone 16 Pro",x["name"]))["udid"])
        break
')"
test -n "$device"
xcrun simctl boot "$device" || xcrun simctl bootstatus "$device"
args=(-project Mile.xcodeproj -scheme Mile -derivedDataPath "$RUNNER_TEMP/mile" CURRENT_PROJECT_VERSION="$GITHUB_RUN_NUMBER")
xcodebuild "${args[@]}" -destination "id=$device" -configuration Debug -parallel-testing-enabled NO -quiet test
app="$RUNNER_TEMP/mile/Build/Products/Debug-iphonesimulator/Mile.app"
ditto -c -k --keepParent "$app" dist/Mile-simulator.zip
xcrun simctl install "$device" "$app"
xcrun simctl status_bar "$device" override --time "9:41" --batteryState charged --batteryLevel 100 || true
for page in 0 1 3; do
    xcrun simctl launch --terminate-running-process "$device" com.teslamatepush.mile -showcase "$page" -AppleLanguages '(zh-Hans)' -AppleLocale zh_CN
    sleep 3
    xcrun simctl io "$device" screenshot "dist/screens/page-$page.png"
done
xcodebuild "${args[@]}" -destination 'generic/platform=iOS' -configuration Release -quiet \
    CODE_SIGNING_ALLOWED=NO CODE_SIGNING_REQUIRED=NO build
mkdir -p "$RUNNER_TEMP/package/Payload"
ditto "$RUNNER_TEMP/mile/Build/Products/Release-iphoneos/Mile.app" "$RUNNER_TEMP/package/Payload/Mile.app"
ditto -c -k --keepParent "$RUNNER_TEMP/package/Payload" dist/Mile-unsigned.ipa
unzip -tq dist/Mile-unsigned.ipa
shasum -a 256 dist/*.ipa >> "$GITHUB_STEP_SUMMARY"
echo "Unsigned device IPA requires signing before installation. Screenshots use sample data." >> "$GITHUB_STEP_SUMMARY"
