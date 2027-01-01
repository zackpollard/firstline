#!/usr/bin/env bash
# Signs the iPhone app and sends it to TestFlight, on one of GitHub's Macs, which is thrown away afterwards. The
# workflow says what each variable is.
set -euo pipefail
umask 077
cd "$(dirname "$0")/../../apps/ios"
keys=$(mktemp -d)
trap 'security delete-keychain "$keys/build.keychain-db" 2>/dev/null || true; rm -rf "$keys"' EXIT

base64 --decode <<<"$CERTIFICATE" >"$keys/distribution.p12"
password=$(openssl rand -hex 24)
security create-keychain -p "$password" "$keys/build.keychain-db"
security set-keychain-settings "$keys/build.keychain-db" # or it locks itself in the middle of a build
security unlock-keychain -p "$password" "$keys/build.keychain-db"
security import "$keys/distribution.p12" -k "$keys/build.keychain-db" -P "$CERTIFICATE_PASSWORD" -T /usr/bin/codesign >/dev/null
security set-key-partition-list -S apple-tool:,apple: -s -k "$password" "$keys/build.keychain-db" >/dev/null
security list-keychains -d user -s "$keys/build.keychain-db"

# Prints one value of a profile, and puts the profile where Xcode looks for it.
profiles="$HOME/Library/Developer/Xcode/UserData/Provisioning Profiles"
mkdir -p "$profiles"
base64 --decode <<<"$PROFILE" >"$profiles/app.mobileprovision"
base64 --decode <<<"$PROFILE_PAGE" >"$profiles/page.mobileprovision"
said() { security cms -D -i "$profiles/$1.mobileprovision" | plutil -extract "$2" raw -o - -; }
team=$(said app TeamIdentifier.0)
id=${APP_ID:-$(sed -n 's/^APP_ID = //p' Firstline.xcconfig)}

xcodebuild archive -quiet -project Firstline.xcodeproj -scheme Firstline -destination generic/platform=iOS \
  -archivePath "$keys/Firstline.xcarchive" CODE_SIGN_STYLE=Manual CODE_SIGN_IDENTITY="Apple Distribution" \
  DEVELOPMENT_TEAM="$team" APP_PROFILE="$(said app Name)" PAGE_PROFILE="$(said page Name)" \
  APP_ID="$id" RELAY="$RELAY" CRITICAL_ALERTS="$CRITICAL_ALERTS" MARKETING_VERSION="${versionName:?}" CURRENT_PROJECT_VERSION="${versionCode:?}"

cat >"$keys/options.plist" <<XML
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>method</key><string>app-store-connect</string>
  <key>signingStyle</key><string>manual</string>
  <key>teamID</key><string>$team</string>
  <key>manageAppVersionAndBuildNumber</key><false/>
  <key>provisioningProfiles</key><dict>
    <key>$id</key><string>$(said app Name)</string>
    <key>$id.page</key><string>$(said page Name)</string>
  </dict>
</dict></plist>
XML
xcodebuild -exportArchive -quiet -archivePath "$keys/Firstline.xcarchive" -exportOptionsPlist "$keys/options.plist" -exportPath "$keys/out"

# With the wrong one, Apple would take the app and never deliver a page to it.
unzip -q "$keys/out/Firstline.ipa" -d "$keys/app"
place=$(codesign -d --entitlements - --xml "$keys/app/Payload/Firstline.app" 2>/dev/null | plutil -extract aps-environment raw -o - -)
[[ $place == production ]] || { echo "::error::The app is signed for Apple's $place service, not for production."; exit 1; }

mkdir "$keys/api"
printf '%s\n' "$UPLOAD_KEY" >"$keys/api/AuthKey_$UPLOAD_KEY_ID.p8"
API_PRIVATE_KEYS_DIR="$keys/api" xcrun altool --upload-app --type ios --file "$keys/out/Firstline.ipa" --apiKey "$UPLOAD_KEY_ID" --apiIssuer "$ISSUER_ID"
echo "Sent $versionName ($versionCode). Apple looks through it for 5 to 30 minutes, then it's in TestFlight."
