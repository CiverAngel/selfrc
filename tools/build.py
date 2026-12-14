"""Build the SelfRC module zip.

    python -I tools/build.py            release zip for real phones (arm64)
    python -I tools/build.py --dev      also an x86_64 zip with dev mode, for the emulator

Steps: regenerate app.css from the approved mockup, run the Go tests,
cross-compile selfrcd, check the bundled scrcpy server's hash, and zip
everything with Magisk's installer stub (KernelSU / APatch ignore it).
"""
import argparse
import hashlib
import os
import shutil
import subprocess
import sys
import zipfile

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
DIST = os.path.join(ROOT, "dist")
SCRCPY = os.path.join(ROOT, "third_party", "scrcpy", "scrcpy-server-v3.3.4")
SCRCPY_SHA256 = "8588238c9a5a00aa542906b6ec7e6d5541d9ffb9b5d0f6e1bc0e365e2303079e"

UPDATE_BINARY = """#!/sbin/sh
# Magisk module installer stub.
umask 022
ui_print() { echo "$1"; }
require_new_magisk() {
  ui_print "*******************************"
  ui_print " 请先安装 Magisk v20.4 或更新版本"
  ui_print "*******************************"
  exit 1
}
OUTFD=$2
ZIPFILE=$3
mount /data 2>/dev/null
[ -f /data/adb/magisk/util_functions.sh ] || require_new_magisk
. /data/adb/magisk/util_functions.sh
[ $MAGISK_VER_CODE -lt 20400 ] && require_new_magisk
install_module
exit 0
"""


def sh(*cmd, env=None):
    print("+", " ".join(cmd))
    subprocess.run(cmd, cwd=ROOT, check=True, env=env)


def go_build(goarch, out, tags, version):
    env = dict(os.environ, CGO_ENABLED="0", GOOS="linux", GOARCH=goarch)
    sh("go", "build", "-trimpath", "-tags", tags,
       "-ldflags", "-s -w -X main.Version=" + version,
       "-o", out, "./cmd/selfrcd", env=env)


def module_version():
    for line in open(os.path.join(ROOT, "module", "module.prop"), encoding="utf-8"):
        if line.startswith("version="):
            return line.split("=", 1)[1].strip().lstrip("v")
    sys.exit("module.prop has no version")


def check_scrcpy():
    digest = hashlib.sha256(open(SCRCPY, "rb").read()).hexdigest()
    if digest != SCRCPY_SHA256:
        sys.exit("scrcpy-server hash mismatch: " + digest)


def add_file(z, src, arc, mode):
    data = open(src, "rb").read()
    if arc.endswith((".sh", ".prop", "update-binary", "updater-script")):
        data = data.replace(b"\r\n", b"\n")
    info = zipfile.ZipInfo(arc, date_time=(2026, 12, 24, 0, 0, 0))
    info.external_attr = (0o100000 | mode) << 16
    info.compress_type = zipfile.ZIP_DEFLATED
    z.writestr(info, data)


def add_text(z, arc, text, mode=0o644):
    info = zipfile.ZipInfo(arc, date_time=(2026, 12, 24, 0, 0, 0))
    info.external_attr = (0o100000 | mode) << 16
    info.compress_type = zipfile.ZIP_DEFLATED
    z.writestr(info, text.encode("utf-8"))


def package(name, binaries):
    path = os.path.join(DIST, name)
    mod = os.path.join(ROOT, "module")
    with zipfile.ZipFile(path, "w") as z:
        add_text(z, "META-INF/com/google/android/update-binary", UPDATE_BINARY, 0o755)
        add_text(z, "META-INF/com/google/android/updater-script", "#MAGISK\n")
        for dirpath, _, files in os.walk(mod):
            for f in sorted(files):
                src = os.path.join(dirpath, f)
                arc = os.path.relpath(src, mod).replace(os.sep, "/")
                add_file(z, src, arc, 0o755 if f.endswith(".sh") else 0o644)
        add_file(z, os.path.join(ROOT, "internal", "web", "static", "app.css"), "webroot/app.css", 0o644)
        add_file(z, SCRCPY, "scrcpy-server.jar", 0o644)
        add_file(z, os.path.join(ROOT, "third_party", "scrcpy", "README.md"), "third_party/scrcpy-README.md", 0o644)
        add_file(z, os.path.join(ROOT, "third_party", "scrcpy", "LICENSE"), "third_party/scrcpy-LICENSE", 0o644)
        add_file(z, os.path.join(ROOT, "THIRD_PARTY_NOTICES.txt"), "THIRD_PARTY_NOTICES.txt", 0o644)
        if os.path.exists(os.path.join(ROOT, "LICENSE")):
            add_file(z, os.path.join(ROOT, "LICENSE"), "LICENSE", 0o644)
        for arch, src in binaries.items():
            add_file(z, src, "bin/selfrcd-" + arch, 0o755)
    size = os.path.getsize(path) / 1e6
    print("built %s (%.1f MB)" % (os.path.relpath(path, ROOT), size))
    return path


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--dev", action="store_true", help="also build an x86_64 dev-mode zip for the emulator")
    ap.add_argument("--skip-tests", action="store_true")
    args = ap.parse_args()

    version = module_version()
    check_scrcpy()
    sh(sys.executable, "-I", "tools/make_app_css.py")
    sh(sys.executable, "-I", "tools/make_notices.py")
    shutil.copyfile(os.path.join(ROOT, "internal", "web", "static", "theme.js"),
                    os.path.join(ROOT, "module", "webroot", "theme.js"))
    if not args.skip_tests:
        sh("go", "test", "./...")

    os.makedirs(os.path.join(DIST, "bin"), exist_ok=True)
    arm64 = os.path.join(DIST, "bin", "selfrcd-arm64")
    go_build("arm64", arm64, "ts_omit_logtail", version)
    package("SelfRC-v%s.zip" % version, {"arm64": arm64})

    if args.dev:
        x64 = os.path.join(DIST, "bin", "selfrcd-x86_64-dev")
        go_build("amd64", x64, "ts_omit_logtail selfrcdev", version + "-dev")
        package("SelfRC-v%s-dev-x86_64.zip" % version, {"x86_64": x64})


if __name__ == "__main__":
    main()
