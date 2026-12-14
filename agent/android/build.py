"""Build the SelfRC 被控端 App (root, no module) with plain Android SDK tools.

    python -I agent/android/build.py

Output: dist/SelfRC-Agent-v<versionName>.apk (arm64 only).

The app is a WebView around the module's own management page
(module/webroot), plus setup.sh that puts the module's service files
(supervisor.sh, service.sh, scrcpy-server.jar and selfrcd, shipped as
lib/arm64-v8a/libselfrcd.so) into /data/adb/selfrc-app and a boot script
into /data/adb/service.d. Needs Go, the Android SDK and JDK 17, and the
same signing key as the controller (see controller/android/build.py).
"""
import importlib.util
import os
import re
import shutil
import sys
import zipfile

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(os.path.dirname(HERE))
DIST = os.path.join(ROOT, "dist")
BUILD = os.path.join(DIST, "agent", "build")


def load(name, path):
    spec = importlib.util.spec_from_file_location(name, path)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


modbuild = load("modbuild", os.path.join(ROOT, "tools", "build.py"))  # go_build, scrcpy check
ctl = load("ctlbuild", os.path.join(ROOT, "controller", "android", "build.py"))  # SDK tools, signing key


def copy_lf(src, dst):
    """Shell scripts must keep Unix line endings whatever git did on checkout."""
    data = open(src, "rb").read().replace(b"\r\n", b"\n")
    with open(dst, "wb") as f:
        f.write(data)


def main():
    manifest = os.path.join(HERE, "AndroidManifest.xml")
    version = re.search(r'android:versionName="([^"]+)"', open(manifest, encoding="utf-8").read()).group(1)
    android_jar = ctl.newest(os.path.join(ctl.SDK, "platforms", "android-*", "android.jar"))

    shutil.rmtree(BUILD, ignore_errors=True)
    for d in ("assets/agent", "assets/payload", "lib/arm64-v8a", "gen", "obj", "dex"):
        os.makedirs(os.path.join(BUILD, d), exist_ok=True)

    # The service program: the same selfrcd as in the module zip.
    modbuild.check_scrcpy()
    lib = os.path.join(BUILD, "lib", "arm64-v8a", "libselfrcd.so")
    modbuild.go_build("arm64", lib, "ts_omit_logtail", modbuild.module_version())

    # The page: the module's management page. The KernelSU insets stylesheet
    # is a network address; the app loads nothing from the network.
    page = os.path.join(BUILD, "assets", "agent")
    html = open(os.path.join(ROOT, "module", "webroot", "index.html"), encoding="utf-8").read()
    html = re.sub(r'<!-- KernelSU serves this internally[^\n]*-->\n<link rel="stylesheet" href="https://mui\.kernelsu\.org/[^"]*">\n', "", html)
    if "http" in html.replace('xmlns="http://www.w3.org/2000/svg"', ""):
        sys.exit("index.html still loads something from the network")
    with open(os.path.join(page, "index.html"), "w", encoding="utf-8", newline="\n") as f:
        f.write(html)
    for f in ("agent.js", "agent.css"):
        shutil.copy(os.path.join(ROOT, "module", "webroot", f), page)
    for f in ("app.css", "theme.js"):
        shutil.copy(os.path.join(ROOT, "internal", "web", "static", f), page)

    # What setup.sh puts in place, and the licenses.
    payload = os.path.join(BUILD, "assets", "payload")
    for src in (os.path.join(HERE, "payload", "setup.sh"), os.path.join(HERE, "payload", "boot.sh"),
                os.path.join(ROOT, "module", "supervisor.sh"), os.path.join(ROOT, "module", "service.sh")):
        copy_lf(src, os.path.join(payload, os.path.basename(src)))
    shutil.copyfile(modbuild.SCRCPY, os.path.join(payload, "scrcpy-server.jar"))
    for f in ("LICENSE", "THIRD_PARTY_NOTICES.txt"):
        shutil.copy(os.path.join(ROOT, f), os.path.join(BUILD, "assets"))
    shutil.copy(os.path.join(ROOT, "third_party", "scrcpy", "LICENSE"), os.path.join(BUILD, "assets", "scrcpy-LICENSE"))

    res_zip = os.path.join(BUILD, "res.zip")
    ctl.sh(ctl.tool("aapt2"), "compile", "--dir", os.path.join(HERE, "res"), "-o", res_zip)
    base = os.path.join(BUILD, "base.apk")
    ctl.sh(ctl.tool("aapt2"), "link", "-o", base, "-I", android_jar, "--manifest", manifest, "-R", res_zip,
           "-A", os.path.join(BUILD, "assets"), "--java", os.path.join(BUILD, "gen"), "--auto-add-overlay")

    sources = [os.path.join(dp, f) for dp, _, fs in os.walk(os.path.join(HERE, "src")) for f in fs if f.endswith(".java")]
    sources += [os.path.join(dp, f) for dp, _, fs in os.walk(os.path.join(BUILD, "gen")) for f in fs if f.endswith(".java")]
    ctl.sh("javac", "--release", "8", "-encoding", "UTF-8", "-nowarn", "-cp", android_jar,
           "-d", os.path.join(BUILD, "obj"), *sources)
    app_jar = os.path.join(BUILD, "app.jar")
    obj = os.path.join(BUILD, "obj")
    with zipfile.ZipFile(app_jar, "w") as z:
        for dp, _, fs in os.walk(obj):
            for f in fs:
                p = os.path.join(dp, f)
                z.write(p, os.path.relpath(p, obj).replace(os.sep, "/"))
    ctl.sh(ctl.tool("d8"), "--release", "--min-api", "26", "--lib", android_jar, "--output", os.path.join(BUILD, "dex"), app_jar)

    unsigned = os.path.join(BUILD, "unsigned.apk")
    with zipfile.ZipFile(base) as src, zipfile.ZipFile(unsigned, "w", zipfile.ZIP_DEFLATED) as out:
        for item in src.infolist():
            out.writestr(item, src.read(item.filename))
        out.write(os.path.join(BUILD, "dex", "classes.dex"), "classes.dex")
        out.write(lib, "lib/arm64-v8a/libselfrcd.so")
    aligned = os.path.join(BUILD, "aligned.apk")
    ctl.sh(ctl.tool("zipalign"), "-p", "-f", "4", unsigned, aligned)

    if not os.path.exists(ctl.KEYSTORE):
        sys.exit("no signing key %s: build the controller once (controller/android/build.py) to create it" % ctl.KEYSTORE)
    os.environ["SELFRC_KS_PASS"] = ctl.keypass()  # through the environment, never on a command line
    out_apk = os.path.join(DIST, "SelfRC-Agent-v%s.apk" % version)
    ctl.sh(ctl.tool("apksigner"), "sign", "--ks", ctl.KEYSTORE, "--ks-pass", "env:SELFRC_KS_PASS",
           "--key-pass", "env:SELFRC_KS_PASS", "--out", out_apk, aligned)
    ctl.sh(ctl.tool("apksigner"), "verify", out_apk)
    print("built %s (%.1f MB)" % (os.path.relpath(out_apk, ROOT), os.path.getsize(out_apk) / 1e6))


if __name__ == "__main__":
    main()
