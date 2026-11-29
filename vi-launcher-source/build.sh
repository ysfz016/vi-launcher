#!/bin/sh
# Builds vi-launcher for Windows (x64) and macOS (universal: Apple Silicon + Intel). Needs Go 1.24+ and Python 3.
set -e
cd "$(dirname "$0")"
rm -rf dist && mkdir -p dist/win dist/mac/vi-launcher.app/Contents/MacOS
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o dist/win/vi-launcher.exe .
GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o dist/vil-arm64 .
GOOS=darwin GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o dist/vil-amd64 .
python3 tools/fatmacho.py dist/mac/vi-launcher.app/Contents/MacOS/vi-launcher dist/vil-arm64 dist/vil-amd64
chmod 755 dist/mac/vi-launcher.app/Contents/MacOS/vi-launcher
rm dist/vil-arm64 dist/vil-amd64
cp macos/Info.plist dist/mac/vi-launcher.app/Contents/Info.plist
printf 'APPL????' > dist/mac/vi-launcher.app/Contents/PkgInfo
cp starters/start-vi-launcher.bat dist/win/
cp starters/start-vi-launcher.command dist/mac/ && chmod 755 dist/mac/start-vi-launcher.command
echo "built dist/win/vi-launcher.exe and dist/mac/vi-launcher.app (+ starters)"
