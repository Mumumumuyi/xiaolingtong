#!/usr/bin/env bash
# Builds build/testapp/demo.apk, the target of scripts/e2e.py.
set -euo pipefail
cd "$(dirname "$0")/.."
SDK="${ANDROID_HOME:-$(cygpath -m "$LOCALAPPDATA")/Android/Sdk}"
BT=$(ls -d "$SDK"/build-tools/* | sort -V | tail -1)
PF=$(ls -d "$SDK"/platforms/android-* | sort -V | tail -1)
JDK="${XLT_JDK:-$(ls -d "/c/Program Files/Microsoft/jdk-21"* | tail -1)}"
O=build/testapp
rm -rf $O && mkdir -p $O/classes $O/gen
"$BT/aapt2" compile --dir testapp/res -o $O/res.zip
"$BT/aapt2" link -I "$PF/android.jar" --manifest testapp/AndroidManifest.xml --java $O/gen -o $O/raw.apk $O/res.zip
"$JDK/bin/javac" -encoding UTF-8 -nowarn -Xlint:-options -source 8 -target 8 -bootclasspath "$PF/android.jar" -cp "$BT/core-lambda-stubs.jar" \
  -d $O/classes testapp/src/com/xlt/demo/*.java $O/gen/com/xlt/demo/R.java
"$JDK/bin/java" -cp "$BT/lib/d8.jar" com.android.tools.r8.D8 --min-api 24 --lib "$PF/android.jar" --output $O $O/classes/com/xlt/demo/*.class
(cd $O && python -c "import zipfile; zipfile.ZipFile('raw.apk','a',zipfile.ZIP_DEFLATED).write('classes.dex')")
"$BT/zipalign" -f 4 $O/raw.apk $O/aligned.apk
KS=build/test.keystore
[ -f $KS ] || "$JDK/bin/keytool" -genkeypair -keystore $KS -storepass android -keypass android -alias test -keyalg RSA -validity 10000 -dname CN=xlt-test
"$JDK/bin/java" -jar "$BT/lib/apksigner.jar" sign --ks $KS --ks-pass pass:android --out $O/demo.apk $O/aligned.apk
ls -l $O/demo.apk
