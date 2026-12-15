"""Build the SelfRC controller APK with plain Android SDK tools (no Gradle).

    python -I controller/android/build.py            # full build
    python -I controller/android/build.py --no-core  # reuse dist/controller/selfrc-core.aar

Output: dist/SelfRC-Controller-v<versionName>.apk (arm64 only).

Needs: Go + gomobile/gobind in GOPATH/bin, Android SDK (ANDROID_HOME) with
build-tools and platform android-34+, NDK, JDK 17. Signing key:
%USERPROFILE%/.selfrc/controller.keystore, created on first build with a
random password in controller.keystore.pass next to it (or set
SELFRC_KEYSTORE_PASS). Neither ever goes into the repository. Keep them:
an APK signed with another key cannot update the installed app.
"""
import argparse
import glob
import os
import re
import secrets
import shutil
import subprocess
import sys
import zipfile

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(os.path.dirname(HERE))
DIST = os.path.join(ROOT, "dist")
BUILD = os.path.join(DIST, "controller", "build")
AAR = os.path.join(DIST, "controller", "selfrc-core.aar")
SDK = os.environ.get("ANDROID_HOME") or os.path.join(os.environ.get("LOCALAPPDATA", ""), "Android", "Sdk")
KEYSTORE = os.path.join(os.path.expanduser("~"), ".selfrc", "controller.keystore")
PASSFILE = KEYSTORE + ".pass"


def keypass():
    """The keystore password: $SELFRC_KEYSTORE_PASS, else the file next to the
    keystore; a new keystore gets a new random one."""
    p = os.environ.get("SELFRC_KEYSTORE_PASS", "").strip()
    if p:
        return p
    if os.path.isfile(PASSFILE):
        return open(PASSFILE, encoding="utf-8").read().strip()
    if os.path.exists(KEYSTORE):
        sys.exit("%s has no password file %s: write the password there or set SELFRC_KEYSTORE_PASS" % (KEYSTORE, PASSFILE))
    os.makedirs(os.path.dirname(KEYSTORE), exist_ok=True)
    p = secrets.token_urlsafe(18)
    fd = os.open(PASSFILE, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(fd, "w", encoding="utf-8") as f:
        f.write(p + "\n")
    return p


def newest(pattern):
    found = sorted(glob.glob(pattern), key=lambda p: [int(x) if x.isdigit() else x for x in re.split(r"(\d+)", p)])
    if not found:
        sys.exit("missing: " + pattern)
    return found[-1]


def tool(name):
    bt = newest(os.path.join(SDK, "build-tools", "*"))
    for ext in ("", ".exe", ".bat"):
        p = os.path.join(bt, name + ext)
        if os.path.exists(p):
            return p
    sys.exit("missing build tool " + name)


def sh(*cmd, env=None, cwd=None):
    print("+", " ".join(os.path.basename(c) if i == 0 else c for i, c in enumerate(cmd)), flush=True)
    subprocess.run(list(cmd), check=True, env=env, cwd=cwd)


def build_core():
    env = dict(os.environ)
    gopath = subprocess.run(["go", "env", "GOPATH"], capture_output=True, text=True, check=True).stdout.strip()
    env["PATH"] = os.path.join(gopath, "bin") + os.pathsep + env["PATH"]
    env["ANDROID_HOME"] = SDK
    env["ANDROID_NDK_HOME"] = newest(os.path.join(SDK, "ndk", "*"))
    env["JAVA_TOOL_OPTIONS"] = "-Dfile.encoding=UTF-8"  # gobind copies Go comments into Java
    os.makedirs(os.path.dirname(AAR), exist_ok=True)
    sh("gomobile", "bind", "-target=android/arm64", "-androidapi", "26", "-tags", "ts_omit_logtail",
       "-ldflags=-s -w", "-trimpath", "-javapkg", "com.selfrc", "-o", AAR, "./controller/core", env=env, cwd=ROOT)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--no-core", action="store_true", help="reuse the existing selfrc-core.aar")
    args = ap.parse_args()

    manifest = os.path.join(HERE, "AndroidManifest.xml")
    version = re.search(r'android:versionName="([^"]+)"', open(manifest, encoding="utf-8").read()).group(1)
    android_jar = newest(os.path.join(SDK, "platforms", "android-*", "android.jar"))

    if not args.no_core or not os.path.exists(AAR):
        build_core()

    shutil.rmtree(BUILD, ignore_errors=True)
    for d in ("assets/ui", "gen", "obj", "dex", "aar"):
        os.makedirs(os.path.join(BUILD, d), exist_ok=True)

    # App pages: controller/ui + the console's stylesheet and theme script.
    ui_dir = os.path.join(BUILD, "assets", "ui")
    for f in os.listdir(os.path.join(ROOT, "controller", "ui")):
        if not f.endswith(".go"):  # embed.go is for SelfRC for Windows
            shutil.copy(os.path.join(ROOT, "controller", "ui", f), ui_dir)
    for f in ("app.css", "theme.js", "squircle.js"):
        shutil.copy(os.path.join(ROOT, "internal", "web", "static", f), ui_dir)
    # Licenses travel with the app (tools/make_notices.py writes the notices).
    for f in ("THIRD_PARTY_NOTICES.txt", "LICENSE"):
        if os.path.exists(os.path.join(ROOT, f)):
            shutil.copy(os.path.join(ROOT, f), ui_dir)

    with zipfile.ZipFile(AAR) as z:
        z.extract("classes.jar", os.path.join(BUILD, "aar"))
        z.extract("jni/arm64-v8a/libgojni.so", os.path.join(BUILD, "aar"))
    core_jar = os.path.join(BUILD, "aar", "classes.jar")

    res_zip = os.path.join(BUILD, "res.zip")
    sh(tool("aapt2"), "compile", "--dir", os.path.join(HERE, "res"), "-o", res_zip)
    base = os.path.join(BUILD, "base.apk")
    sh(tool("aapt2"), "link", "-o", base, "-I", android_jar, "--manifest", manifest, "-R", res_zip,
       "-A", os.path.join(BUILD, "assets"), "--java", os.path.join(BUILD, "gen"), "--auto-add-overlay")

    sources = glob.glob(os.path.join(HERE, "src", "**", "*.java"), recursive=True)
    sources += glob.glob(os.path.join(BUILD, "gen", "**", "*.java"), recursive=True)
    sh("javac", "--release", "8", "-encoding", "UTF-8", "-nowarn", "-cp", android_jar + os.pathsep + core_jar,
       "-d", os.path.join(BUILD, "obj"), *sources)
    app_jar = os.path.join(BUILD, "app.jar")
    with zipfile.ZipFile(app_jar, "w") as z:
        obj = os.path.join(BUILD, "obj")
        for p in glob.glob(os.path.join(obj, "**", "*.class"), recursive=True):
            z.write(p, os.path.relpath(p, obj).replace(os.sep, "/"))
    sh(tool("d8"), "--release", "--min-api", "26", "--lib", android_jar, "--output", os.path.join(BUILD, "dex"), app_jar, core_jar)

    unsigned = os.path.join(BUILD, "unsigned.apk")
    with zipfile.ZipFile(base) as src, zipfile.ZipFile(unsigned, "w", zipfile.ZIP_DEFLATED) as out:
        for item in src.infolist():
            out.writestr(item, src.read(item.filename))
        out.write(os.path.join(BUILD, "dex", "classes.dex"), "classes.dex")
        out.write(os.path.join(BUILD, "aar", "jni", "arm64-v8a", "libgojni.so"), "lib/arm64-v8a/libgojni.so")
    aligned = os.path.join(BUILD, "aligned.apk")
    sh(tool("zipalign"), "-p", "-f", "4", unsigned, aligned)

    # The password goes through the environment, never on a command line (logs, ps).
    os.environ["SELFRC_KS_PASS"] = keypass()
    if not os.path.exists(KEYSTORE):
        sh("keytool", "-genkeypair", "-keystore", KEYSTORE, "-alias", "selfrc", "-keyalg", "RSA", "-keysize", "2048",
           "-validity", "36500", "-storepass:env", "SELFRC_KS_PASS", "-keypass:env", "SELFRC_KS_PASS",
           "-dname", "CN=SelfRC Controller")
    out_apk = os.path.join(DIST, "SelfRC-Controller-v%s.apk" % version)
    sh(tool("apksigner"), "sign", "--ks", KEYSTORE, "--ks-pass", "env:SELFRC_KS_PASS", "--key-pass", "env:SELFRC_KS_PASS",
       "--out", out_apk, aligned)
    sh(tool("apksigner"), "verify", out_apk)
    print("built %s (%.1f MB)" % (os.path.relpath(out_apk, ROOT), os.path.getsize(out_apk) / 1e6))


if __name__ == "__main__":
    main()
