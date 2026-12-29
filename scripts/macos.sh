#!/usr/bin/env bash
# Build the CLI together with its private XPC broker, signing inside-out.
set -euo pipefail
cd "$(dirname "$0")/.."
[[ $(uname -s) == Darwin && $(id -u) != 0 ]] || { echo "Use a non-root macOS account" >&2; exit 1; }
for tool in go python3 rustc cargo cmake ninja codesign xcrun; do
  command -v "$tool" >/dev/null || { echo "Missing $tool" >&2; exit 1; }
done
mkdir -p bin
tmp=$(mktemp -d "$PWD/bin/mac.XXXXXXXX")
trap 'rm -rf -- "$tmp"' EXIT
app="$tmp/Chicken.app"
svc="$app/Contents/XPCServices/dev.nullbytes.Chicken.Runner.xpc"
project="$app/Contents/XPCServices/dev.nullbytes.Chicken.Project.xpc"
bin="$svc/Contents/MacOS"
mkdir -p "$bin" "$svc/Contents/Resources" "$app/Contents/"{MacOS,Resources} "$project/Contents/"{MacOS,Resources}
export MACOSX_DEPLOYMENT_TARGET=13.0
CGO_ENABLED=1 go build -trimpath -o "$tmp/chicken" ./cmd/chicken
CGO_ENABLED=0 go build -trimpath -o "$bin/worker" ./cmd/worker
CGO_ENABLED=0 go build -trimpath -o "$project/Contents/MacOS/launcher" ./cmd/launcher
CGO_ENABLED=0 go -C macos/buildscript build -mod=readonly -trimpath -o "$project/Contents/MacOS/cargo-runner" .
cp sandbox/provider.cmake "$project/Contents/Resources/"
cp macos/cc.rs "$project/Contents/Resources/"
xcrun clang -Wall -O2 -fobjc-arc -framework Foundation macos/Broker.m -o "$app/Contents/MacOS/Broker"
xcrun clang -Wall -O2 -fobjc-arc -framework Foundation macos/Runner.m -o "$bin/Runner"
cp "$bin/worker" "$bin/Runner" "$project/Contents/MacOS/"
python3 macos/package.py "$tmp"
identity=${CHICKEN_SIGN_IDENTITY:--}
sign() { codesign --force --timestamp=none --sign "$identity" "$@"; }
for helper in "$bin/worker" "$project/Contents/MacOS/"{worker,launcher,cargo-runner}; do
  sign --entitlements "$tmp/inherit.plist" "$helper"
done
sign --entitlements "$tmp/sandbox.plist" "$svc"
sign --entitlements "$tmp/project.plist" "$project"
sign "$app"
sign "$tmp/chicken"
codesign --verify --deep --strict --verbose=2 "$app"
if [[ -e bin/Chicken.app ]]; then mv bin/Chicken.app "$tmp/old.app"; fi
mv "$app" bin/Chicken.app
mv "$tmp/chicken" bin/chicken
echo "Keep bin/chicken and bin/Chicken.app together. Run bin/chicken init on a new host."
