#!/bin/bash
# JVM 单元测试（Android stub，不用真机）。
# 用法：bash tests/run_tests.sh（在 phone-agent-apk 目录下）
# Issue #8：干净检出可复现——JDK/SDK 路径可由环境变量覆盖，
# 外部依赖缺失时自动从 Maven Central 拉取固定版本并校验哈希。
set -e
cd "$(dirname "$0")/.."

# Issue #8：JDK/SDK 路径参数化（CI 用 JAVA_HOME / ANDROID_SDK_ROOT），
# 本地默认沿用原来的 /home/hatch 下路径。
export JAVA_HOME=${JAVA_HOME:-${JDK_HOME:-/home/hatch/build-tools/jdk17}}
export PATH=$JAVA_HOME/bin:$PATH
SDK=${ANDROID_SDK_ROOT:-${ANDROID_SDK:-/home/hatch/android-sdk}}
ANDROID_JAR=$SDK/platforms/android-34/android.jar

# 外部依赖：固定版本 + 可信哈希，缺失自动拉取、校验失败停止测试。
# org.json：Maven Central 该版本只发布 .md5/.sha1，无官方 .sha256，
# 故用官方 SHA-1 校验（2026-12-01 浏览器核实目录清单与 sha1 文件）。
JSON_JAR=tests/libs/json-20240303.jar
JSON_URL=https://repo1.maven.org/maven2/org/json/json/20240303/json-20240303.jar
JSON_SHA1=0ebb88e8fb5122b7506d5cf1d69f1ccdb790d22a
# ZXing core：与 build.sh 同值（SHA-256）。
ZXING=libs/core-3.5.3.jar
ZXING_URL=https://repo1.maven.org/maven2/com/google/zxing/core/3.5.3/core-3.5.3.jar
ZXING_SHA256=8d8064c1636fdaef7189dd9055c7d59950a8940a12f2293956446ec3c109fd82

ensure_jar() { # $1=路径 $2=下载地址 $3=校验工具 $4=哈希值
  local jar="$1" url="$2" tool="$3" hash="$4"
  if [ -s "$jar" ] && echo "$hash  $jar" | "$tool" -c - >/dev/null 2>&1; then
    return 0
  fi
  if [ -e "$jar" ]; then
    echo "警告：$jar 哈希不符（可能旧版本或下载损坏），重拉固定版本" >&2
    rm -f "$jar"
  else
    echo "== 拉取 $jar（Maven Central） =="
  fi
  mkdir -p "$(dirname "$jar")"
  curl -L --max-time 180 -o "$jar" "$url"
  echo "$hash  $jar" | "$tool" -c - || {
    echo "错误：$jar 校验失败，停止测试" >&2
    rm -f "$jar"
    exit 1
  }
}

ensure_jar "$JSON_JAR" "$JSON_URL" sha1sum "$JSON_SHA1"
ensure_jar "$ZXING" "$ZXING_URL" sha256sum "$ZXING_SHA256"

OUT=out/tests
rm -rf $OUT && mkdir -p $OUT/stubs $OUT/prod $OUT/test

echo "== 编译 stubs =="
javac -encoding UTF-8 -source 8 -target 8 -nowarn -cp "$ANDROID_JAR" \
  -d $OUT/stubs $(find tests/stubs -name "*.java")

echo "== 编译 production（测试子集） =="
javac -encoding UTF-8 -source 8 -target 8 -nowarn \
  -cp "$OUT/stubs:$JSON_JAR:$ANDROID_JAR:$ZXING" -d $OUT/prod \
  src/com/gsic/app/TokenManager.java src/com/gsic/app/SecurePrefs.java \
  src/com/gsic/app/PairingManager.java src/com/gsic/app/AgentPrompt.java \
  src/com/gsic/app/AppInfo.java src/com/gsic/app/UpdateManager.java

echo "== 编译 tests =="
javac -encoding UTF-8 -source 8 -target 8 -nowarn \
  -cp "$OUT/stubs:$OUT/prod:$JSON_JAR:$ANDROID_JAR:$ZXING" -d $OUT/test \
  $(find tests/src -name "*.java")

echo "== 运行 =="
FAIL=0
for T in TestPairing TestTokenDefault TestUpdateSha TestAgentPrompt; do
  echo "--- $T ---"
  java -Dfile.encoding=UTF-8 -cp "$OUT/stubs:$OUT/prod:$OUT/test:$JSON_JAR:$ANDROID_JAR:$ZXING" test.$T || FAIL=1
done
if [ "$FAIL" = 0 ]; then
  echo "全部测试通过"
else
  echo "有测试失败"
  exit 1
fi
