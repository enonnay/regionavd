#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

: "${ANDROID_HOME:?Set ANDROID_HOME to the Android SDK directory}"
tools="$ANDROID_HOME/build-tools/35.0.0"
android_jar="$ANDROID_HOME/platforms/android-35/android.jar"
output="$PWD/build"
keystore="$output/probe.keystore"

mkdir -p "$output"
scratch=$(mktemp -d "$output/guest.XXXXXXXX")
trap 'rm -rf -- "$scratch"' EXIT
mkdir -p "$scratch/classes" "$scratch/dex"

javac --release 8 -classpath "$android_jar" -d "$scratch/classes" guest/GuestProbe.java
"$tools/d8" --lib "$android_jar" --min-api 35 --output "$scratch/dex" \
    "$scratch/classes/local/regionavd/probe/GuestProbe.class"
"$tools/aapt2" link -I "$android_jar" --manifest guest/AndroidManifest.xml \
    -o "$scratch/probe-unsigned.apk"
(
    cd "$scratch/dex"
    "$tools/aapt" add "$scratch/probe-unsigned.apk" classes.dex >/dev/null
)
"$tools/zipalign" -f 4 "$scratch/probe-unsigned.apk" "$scratch/probe-aligned.apk"
if [[ ! -f "$keystore" ]]; then
    keytool -genkeypair -noprompt -dname "CN=RegionAVD local test probe" -alias regionavd \
        -keyalg RSA -keysize 2048 -validity 3650 -keystore "$keystore" \
        -storepass regionavd-local -keypass regionavd-local
fi
"$tools/apksigner" sign --ks "$keystore" --ks-key-alias regionavd \
    --ks-pass pass:regionavd-local --key-pass pass:regionavd-local \
    --out "$scratch/guest-probe.apk" "$scratch/probe-aligned.apk"
"$tools/apksigner" verify "$scratch/guest-probe.apk"
mv "$scratch/guest-probe.apk" "$output/guest-probe.apk"
echo "Built $output/guest-probe.apk"
