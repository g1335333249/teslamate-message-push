#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
[[ "${GITHUB_ACTIONS:-}" = true ]] || { echo "Run through GitHub Actions"; exit 1; }
bash ci/vehicle.sh
mkdir -p dist
xcodebuild -version
if [[ ! -f Watch/Assets.xcassets/WatchIcon.appiconset/Mile.png ]]; then swift ci/icon.swift; fi
variant=${1:-Mile}
case "$variant" in
    Mile) xcodegen generate ;;
    MilePlus) xcodegen generate --spec plus.yml ;;
    *) exit 2 ;;
esac
args=(-project Mile.xcodeproj -scheme Mile -derivedDataPath "$RUNNER_TEMP/$variant" CURRENT_PROJECT_VERSION="$GITHUB_RUN_NUMBER")
xcodebuild "${args[@]}" -destination 'generic/platform=iOS' -configuration Release -quiet \
    CODE_SIGNING_ALLOWED=NO CODE_SIGNING_REQUIRED=NO build
mkdir -p "$RUNNER_TEMP/$variant-package/Payload"
ditto "$RUNNER_TEMP/$variant/Build/Products/Release-iphoneos/Mile.app" "$RUNNER_TEMP/$variant-package/Payload/Mile.app"
ditto -c -k --keepParent "$RUNNER_TEMP/$variant-package/Payload" "dist/$variant-unsigned.ipa"
unzip -tq "dist/$variant-unsigned.ipa"
if [[ "$variant" == MilePlus ]]; then
    find "$RUNNER_TEMP/$variant-package/Payload" -name MileWatch.app | grep -q MileWatch
    test -d "$RUNNER_TEMP/$variant-package/Payload/Mile.app/PlugIns/MileWidgets.appex"
fi
shasum -a 256 "dist/$variant-unsigned.ipa" >> "$GITHUB_STEP_SUMMARY"
echo "Unsigned device IPA requires signing before installation." >> "$GITHUB_STEP_SUMMARY"
