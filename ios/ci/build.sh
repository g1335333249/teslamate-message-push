#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
[[ "${GITHUB_ACTIONS:-}" = true ]] || { echo "Run through GitHub Actions"; exit 1; }
mkdir -p dist
xcodebuild -version
swift ci/icon.swift
variant=${1:-Mile}
case "$variant" in
    Mile) xcodegen generate ;;
    MilePlus) xcodegen generate --spec plus.yml ;;
    *) exit 2 ;;
esac
args=(-project Mile.xcodeproj -scheme Mile -derivedDataPath "$RUNNER_TEMP/mile" CURRENT_PROJECT_VERSION="$GITHUB_RUN_NUMBER")
xcodebuild "${args[@]}" -destination 'generic/platform=iOS' -configuration Release -quiet \
    CODE_SIGNING_ALLOWED=NO CODE_SIGNING_REQUIRED=NO build
mkdir -p "$RUNNER_TEMP/package/Payload"
ditto "$RUNNER_TEMP/mile/Build/Products/Release-iphoneos/Mile.app" "$RUNNER_TEMP/package/Payload/Mile.app"
ditto -c -k --keepParent "$RUNNER_TEMP/package/Payload" "dist/$variant-unsigned.ipa"
unzip -tq "dist/$variant-unsigned.ipa"
if [[ "$variant" == MilePlus ]]; then
    find "$RUNNER_TEMP/package/Payload" -name MileWatch.app | grep -q MileWatch
    test -d "$RUNNER_TEMP/package/Payload/Mile.app/PlugIns/MileWidgets.appex"
fi
shasum -a 256 dist/*.ipa >> "$GITHUB_STEP_SUMMARY"
echo "Unsigned device IPA requires signing before installation." >> "$GITHUB_STEP_SUMMARY"
