#!/usr/bin/env bash
# Only the build gets the key, and only as files outside the checkout.
set -euo pipefail
umask 077
export ANDROID_KEYS
ANDROID_KEYS=$(mktemp -d)
trap 'rm -rf "$ANDROID_KEYS"' EXIT
base64 --decode <<<"$KEYSTORE" >"$ANDROID_KEYS/$1.jks"
# Escape backslashes and whitespace for java.util.Properties.
python3 - "$1" >"$ANDROID_KEYS/key.properties" <<'PY'
import json, os, sys

alias = sys.argv[1]
password = json.dumps(os.environ["PASSWORD"])[1:-1].replace(" ", r"\ ")
print(f"storeFile={alias}.jks\nkeyAlias={alias}\nstorePassword={password}\nkeyPassword={password}")
PY
unset KEYSTORE PASSWORD
cd apps/android
./gradlew --console=plain --no-daemon "$2" -PversionName="${versionName:?}" -PversionCode="${versionCode:?}"
