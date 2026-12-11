#!/usr/bin/env bash
# Builds the phone-side helper into internal/device/assets/helper.jar (needs JDK 17+ and Android build-tools).
set -euo pipefail
cd "$(dirname "$0")/.."
SDK="${ANDROID_HOME:-$(cygpath -m "$LOCALAPPDATA")/Android/Sdk}"
BT=$(ls -d "$SDK"/build-tools/* | sort -V | tail -1)
PF=$(ls -d "$SDK"/platforms/android-* | sort -V | tail -1)
JDK="${XLT_JDK:-$(ls -d "/c/Program Files/Microsoft/jdk-21"* | tail -1)}"
OUT=build/helper
rm -rf "$OUT" && mkdir -p "$OUT/classes" internal/device/assets
"$JDK/bin/javac" -encoding UTF-8 -nowarn -Xlint:-options -source 8 -target 8 -bootclasspath "$PF/android.jar" \
  -cp "$BT/core-lambda-stubs.jar" -d "$OUT/classes" helper/src/com/xlt/*.java
"$JDK/bin/java" -cp "$BT/lib/d8.jar" com.android.tools.r8.D8 --release --min-api 24 --lib "$PF/android.jar" \
  --output internal/device/assets/helper.jar "$OUT"/classes/com/xlt/*.class
ls -l internal/device/assets/helper.jar
