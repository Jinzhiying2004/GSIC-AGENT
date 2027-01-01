#!/bin/bash
# 手工编译 APK（aapt2 + javac + d8 + apksigner），无需 Gradle
set -e
cd "$(dirname "$0")"

export JAVA_HOME=${JAVA_HOME:-${JDK_HOME:-/home/hatch/build-tools/jdk17}}
export PATH=$JAVA_HOME/bin:$PATH
# Issue #8：SDK 路径可由环境变量覆盖（CI 用 ANDROID_SDK_ROOT），本地默认沿用原路径
SDK=${ANDROID_SDK_ROOT:-${ANDROID_SDK:-/home/hatch/android-sdk}}
BT=$SDK/build-tools/34.0.0
PLAT=$SDK/platforms/android-34/android.jar
OUT=out

# Issue #9：版本一致性校验（v4.42 发布包与源码版本不一致的教训）。
# AndroidManifest.xml、AppInfo.VERSION、已提交的 version.json 三处
# 必须一致，否则停止打包——发版前在本地就拦住，不许带着不一致
# 的版本出包。version.json 由本脚本在打包成功后按 Manifest 重写，
# 故只校验“已提交的 version.json”（若存在）与 Manifest 是否一致。
python3 - <<'EOF'
import json, re, subprocess, sys
m = open('AndroidManifest.xml').read()
vn = re.search(r'versionName="([\d.]+)"', m).group(1)
vc = re.search(r'versionCode="(\d+)"', m).group(1)
appinfo = open('src/com/gsic/app/AppInfo.java').read()
av = re.search(r'VERSION = "([\d.]+)"', appinfo).group(1)
errs = []
if av != vn:
    errs.append('AppInfo.VERSION=%s 与 Manifest versionName=%s 不一致' % (av, vn))
try:
    vj = json.load(open('version.json'))
    if str(vj.get('version')) != vn or int(vj.get('versionCode', -1)) != int(vc):
        errs.append('version.json=%s/%s 与 Manifest %s/%s 不一致'
                    % (vj.get('version'), vj.get('versionCode'), vn, vc))
except FileNotFoundError:
    pass
if errs:
    print('错误：版本不一致，停止打包（Issue #9）', file=sys.stderr)
    for e in errs:
        print('  - ' + e, file=sys.stderr)
    sys.exit(1)
print('版本一致：%s/%s（Manifest/AppInfo/version.json）' % (vn, vc))
try:
    rev = subprocess.check_output(['git', 'rev-parse', '--short', 'HEAD'],
                                  text=True).strip()
    print('源码提交：' + rev)
except Exception:
    pass
EOF

# 启动器图标以 base64 内嵌在 tools/launcher_icons.b64.json（文本推送管线无法传输二进制 PNG）；
# 构建前若 PNG 缺失则自动还原，不影响正常构建。
python3 - <<'EOF'
import json, base64, os
icons = json.load(open('tools/launcher_icons.b64.json'))
for path, b64 in icons.items():
    if not os.path.exists(path):
        os.makedirs(os.path.dirname(path), exist_ok=True)
        open(path, 'wb').write(base64.b64decode(b64))
        print('已还原图标', path)
EOF

# vdinput.dex：虚拟屏输入注入（root 下经 app_process 调用），二进制不进推送管线；
# 缺失或源码更新时自动从 tools/VdInput.java + VdTap.java 重编。
if [ ! -f assets/vdinput.dex ] || [ tools/VdInput.java -nt assets/vdinput.dex ] || [ tools/VdTap.java -nt assets/vdinput.dex ]; then
  echo "== vdinput.dex 重编 =="
  mkdir -p $OUT/vdinput_classes $OUT/vdinput_dex
  javac -encoding UTF-8 -source 8 -target 8 -nowarn -classpath $PLAT -d $OUT/vdinput_classes \
    tools/VdInput.java tools/VdTap.java
  $BT/d8 --min-api 26 --lib $PLAT --output $OUT/vdinput_dex \
    $(find $OUT/vdinput_classes -name "*.class")
  cp $OUT/vdinput_dex/classes.dex assets/vdinput.dex
  echo "vdinput.dex 已生成"
fi

# gsic-tsnet：内置 Tailscale 节点小进程（linux-arm64，tsnet 库原创程序，源码 tools/gsic-tsnet）。
# 二进制不进 git 推送管线；缺失或源码更新时，若本机有 Go 则自动交叉编译重编，
# 无 Go 时沿用已有二进制；两者都没有则直接报错，不静默出一个没有节点的包。
if [ ! -f assets/gsic-tsnet ] || [ ! -s assets/gsic-tsnet ] || [ tools/gsic-tsnet/main.go -nt assets/gsic-tsnet ] || [ tools/gsic-tsnet/go.mod -nt assets/gsic-tsnet ] || [ tools/gsic-tsnet/go.sum -nt assets/gsic-tsnet ]; then
  # 注意：tsnet 依赖的 go-json-experiment/json 已升到 v1.27.2（2026-12-10，
  # Issue #8 跟进：旧原型版在 Go 1.27 下编译失败，`go test ./...` 被
  # alias.go 缺符号挡住）。2026-12-13 Issue #10 跟进：x/net 升 v0.64.0
  # （修 GO-2026-7051/7052），go.mod 加 toolchain go1.26.12（1.26.11
  # 标准库有 GO-2026-7037/7039/7049/7051/7052 符号级命中，1.26.12 已修）；
  # 本机 go 若仍是 1.26.11，靠 toolchain 指令自动下载 1.26.12（需联网一次）。
  # 重编条件含 go.mod/go.sum：只升依赖不改 main.go 时也必须重编，
  # 否则会把旧依赖的二进制打进包。
  if [ -x "$HOME/workspace/.go126/bin/go" ]; then
    echo "== gsic-tsnet 交叉编译（linux/arm64，Go 1.26.12 + jsonv2） =="
    export PATH="$HOME/workspace/.go126/bin:$PATH"
    export GOEXPERIMENT=jsonv2
    export GOPATH="$HOME/workspace/.gopath" GOMODCACHE="$HOME/workspace/.go-modcache"
    # Go 编译中间文件绝不能走 /tmp（512MB tmpfs，tsnet 包一编译就满盘）：
    export GOCACHE="$HOME/workspace/.go-build-cache" TMPDIR="$HOME/workspace/.tmp"
    mkdir -p "$GOCACHE" "$TMPDIR"
    export GOFLAGS=-mod=mod CGO_ENABLED=0 GOOS=linux GOARCH=arm64
    (cd tools/gsic-tsnet && go build -trimpath -ldflags "-s -w" -o ../../assets/gsic-tsnet .)
    chmod +x assets/gsic-tsnet
  elif [ ! -s assets/gsic-tsnet ]; then
    echo "错误：assets/gsic-tsnet 缺失且本机无 Go（应位于 ~/workspace/.go126/bin/go，toolchain 指令会拉 1.26.12），无法内置 Tailscale 节点" >&2
    exit 1
  else
    echo "警告：无 Go，沿用已有 assets/gsic-tsnet（源码有更新但未重编）"
  fi
fi
ls -lh assets/gsic-tsnet

# cloudflared：内置隧道二进制（linux-arm64 静态版，官方 GitHub releases）。
# Issue #6：固定版本 + 每次构建都校验 SHA-256（不再走 releases/latest；
# 升版本时改下面两处常量：CLOUDFLARED_VERSION 与 CLOUDFLARED_SHA256，
# 哈希以官方发布页该版本 SHA256 Checksums 里的 cloudflared-linux-arm64 为准，
# 并以官方版本下载地址拉到的文件实测哈希交叉核对）。
# 二进制不进 git 推送管线；缺失或哈希不符时自动重拉固定版本，校验失败则停打包。
CLOUDFLARED_VERSION=2026.11.2
CLOUDFLARED_SHA256=04a7b7f08bce85d56b26ffe1fdbfbb21a074495a363d16f0783c40e25b5c5281
if [ ! -f assets/cloudflared ] || [ ! -s assets/cloudflared ]; then
  echo "== cloudflared 拉取（构建时，官方 releases，固定版本 $CLOUDFLARED_VERSION） =="
  curl -L --max-time 180 -o assets/cloudflared \
    https://github.com/cloudflare/cloudflared/releases/download/$CLOUDFLARED_VERSION/cloudflared-linux-arm64
  chmod +x assets/cloudflared
fi
if ! echo "$CLOUDFLARED_SHA256  assets/cloudflared" | sha256sum -c -; then
  echo "警告：assets/cloudflared 哈希不符（可能旧版本或下载损坏），重拉固定版本 $CLOUDFLARED_VERSION" >&2
  rm -f assets/cloudflared
  curl -L --max-time 180 -o assets/cloudflared \
    https://github.com/cloudflare/cloudflared/releases/download/$CLOUDFLARED_VERSION/cloudflared-linux-arm64
  chmod +x assets/cloudflared
  echo "$CLOUDFLARED_SHA256  assets/cloudflared" | sha256sum -c - || {
    echo "错误：cloudflared $CLOUDFLARED_VERSION 校验失败，停止打包" >&2
    rm -f assets/cloudflared
    exit 1
  }
fi
ls -lh assets/cloudflared

# ZXing core：二维码生成（连接智能体页，com.google.zxing:core:3.5.3）。
# 二进制 jar 不进 git 推送管线；构建时缺失则从 Maven Central 拉取并校验 sha256。
ZXING_JAR=libs/core-3.5.3.jar
ZXING_SHA256=8d8064c1636fdaef7189dd9055c7d59950a8940a12f2293956446ec3c109fd82
if [ ! -f $ZXING_JAR ] || [ ! -s $ZXING_JAR ]; then
  echo "== ZXing core 拉取（构建时，Maven Central） =="
  mkdir -p libs
  curl -L --max-time 180 -o $ZXING_JAR \
    https://repo1.maven.org/maven2/com/google/zxing/core/3.5.3/core-3.5.3.jar
fi
echo "$ZXING_SHA256  $ZXING_JAR" | sha256sum -c - || {
  echo "错误：$ZXING_JAR 校验失败（可能下载损坏），删掉重拉" >&2
  rm -f $ZXING_JAR
  exit 1
}
ls -lh $ZXING_JAR

rm -rf $OUT && mkdir -p $OUT/compiled $OUT/gen $OUT/classes $OUT/dex

echo "== 1/6 aapt2 compile =="
$BT/aapt2 compile --dir res -o $OUT/compiled/

echo "== 2/6 aapt2 link =="
# targetSdk 刻意定 28（Android 9）：Android 10+ 对 targetSdk>=29 的应用
# 用 SELinux 禁止执行私有目录里的二进制文件（W^X 限制），官方 Termux
# 也是靠 targetSdk=28 绕开的。targetSdk 34 会导致 Termux bash 报 Permission denied。
$BT/aapt2 link -o $OUT/base.apk -I $PLAT \
  --manifest AndroidManifest.xml -A assets \
  --java $OUT/gen $OUT/compiled/*.flat \
  --min-sdk-version 26 --target-sdk-version 28

echo "== 3/6 javac =="
javac -encoding UTF-8 -source 8 -target 8 -nowarn -classpath $PLAT:libs/core-3.5.3.jar -d $OUT/classes \
  $(find src -name "*.java") $(find $OUT/gen -name "*.java")

echo "== 4/6 d8 =="
$BT/d8 --min-api 26 --lib $PLAT --output $OUT/dex \
  $(find $OUT/classes -name "*.class") libs/core-3.5.3.jar

echo "== 5/6 打包 dex =="
cp $OUT/base.apk $OUT/app.apk
python3 -c "
import zipfile
z = zipfile.ZipFile('$OUT/app.apk', 'a', zipfile.ZIP_STORED)
z.write('$OUT/dex/classes.dex', 'classes.dex')
z.close()
print('dex 已加入')
"

echo "== 6/6 对齐 + 签名 =="
if [ ! -f debug.keystore ]; then
  keytool -genkeypair -keystore debug.keystore -alias androiddebugkey \
    -keyalg RSA -keysize 2048 -validity 10950 \
    -storepass android -keypass android \
    -dname "CN=Android Debug,O=Android,C=US" 2>/dev/null
fi
$BT/zipalign -f 4 $OUT/app.apk $OUT/app-aligned.apk
VN=$(grep -o 'versionName="[0-9.]*"' AndroidManifest.xml | grep -o '[0-9.]*')
APK=../gsic-$VN.apk
$BT/apksigner sign --ks debug.keystore --ks-pass pass:android --key-pass pass:android \
  --out $APK $OUT/app-aligned.apk

echo "== 验签 =="
$BT/apksigner verify --print-certs $APK | head -4
ls -la $APK

echo "== 生成 version.json（应用内更新用，发布时填写 apkUrl） =="
python3 -c "
import hashlib, json, re
m = open('AndroidManifest.xml').read()
vc = re.search(r'versionCode=\"(\d+)\"', m).group(1)
vn = re.search(r'versionName=\"([\d.]+)\"', m).group(1)
apk_url = ('https://github.com/Jinzhiying2004/GSIC-AGENT'
           '/releases/download/v%s/gsic-%s.apk' % (vn, vn))
# Issue #3：version.json 带所编 APK 的 SHA-256（签名后算），
# 自更新下载后验 hash，不匹配拒绝安装
h = hashlib.sha256()
with open('../gsic-%s.apk' % vn, 'rb') as f:
    for c in iter(lambda: f.read(65536), b''): h.update(c)
json.dump({'version': vn, 'versionCode': int(vc), 'apkUrl': apk_url,
           'notes': '', 'sha256': h.hexdigest()},
          open('../version.json', 'w'), ensure_ascii=False, indent=2)
print(open('../version.json').read())
"
echo "提示：version.json 已自动填 Release 直链；发版时把 version.json 提交进仓库根目录、APK 传到对应 Release，软件内自更新即通"

echo "== 7/7 归档热补丁基线 =="
VC=$(grep -o 'versionCode="[0-9]*"' AndroidManifest.xml | grep -o '[0-9]*')
rm -rf baselines/$VC && mkdir -p baselines/$VC
cp -r $OUT/classes baselines/$VC/classes
cp -r $OUT/gen baselines/$VC/gen
python3 -c "
import hashlib, json, os
def sha(p):
    h = hashlib.sha256()
    with open(p, 'rb') as f:
        for c in iter(lambda: f.read(65536), b''): h.update(c)
    return h.hexdigest()
snap = {}
for top in ('res', 'assets'):
    if os.path.isdir(top):
        for dp, _, fns in os.walk(top):
            for fn in sorted(fns):
                p = os.path.join(dp, fn)
                snap[os.path.relpath(p)] = sha(p)
snap['AndroidManifest.xml'] = sha('AndroidManifest.xml')
json.dump(snap, open('baselines/$VC/snap.json', 'w'), indent=1)
print('基线已归档：baselines/$VC（含 classes/gen/资源快照）')
"
