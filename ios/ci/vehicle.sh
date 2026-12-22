#!/usr/bin/env bash
# Device-only SDK archive. Never linked into widgets or watchOS.
set -euo pipefail
[[ "${GITHUB_ACTIONS:-}" = true ]] || exit 1
cd "$(dirname "$0")/../VehicleBridge"
mkdir -p ../Generated
if [[ -s ../Generated/libMileVehicle.a ]]; then exit 0; fi
go mod verify
go test -race ./...
sdk="$(xcrun --sdk iphoneos --show-sdk-path)"
export CC="$(xcrun --sdk iphoneos --find clang) -arch arm64 -isysroot $sdk -miphoneos-version-min=17.0"
CGO_ENABLED=1 GOOS=ios GOARCH=arm64 go build -mod=readonly -buildmode=c-archive -trimpath -o ../Generated/libMileVehicle.a .
