#!/bin/sh
# Starts vi-launcher (vi-launcher.app next to this file).
# It first clears macOS's "downloaded from the internet" quarantine on the app, so you don't
# have to approve it in System Settings, then opens it. vi-launcher opens its page in your browser.
cd "$(dirname "$0")" || exit 1
APP="$PWD/vi-launcher.app"
if [ ! -d "$APP" ]; then
  echo "vi-launcher.app is not next to this file: keep both in the same folder."
  printf "Press Return to close. "; read -r _; exit 1
fi
xattr -dr com.apple.quarantine "$APP" 2>/dev/null
xattr -d com.apple.quarantine "$0" 2>/dev/null
chmod +x "$APP/Contents/MacOS/vi-launcher" 2>/dev/null
if open "$APP"; then
  echo "vi-launcher started: its page opens in your browser. You can close this window."
else
  echo "macOS would not open vi-launcher.app (see the message above)."
  printf "Press Return to close. "; read -r _
fi
