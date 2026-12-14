#!/bin/sh
# Build the iOS IPA and/or run the iOS simulator check on GitHub's macOS
# runners (this PC is Windows; both need Xcode).
#
#   sh tools/ios_cloud_build.sh          # IPA -> dist/SelfRC-Controller-iOS-v<version>.ipa (unsigned)
#   sh tools/ios_cloud_build.sh check    # simulator check -> dist/ioscheck-ci-<run>/{ioscheck-duo,ioscheck-old}/ (summary.txt + screenshots)
#   sh tools/ios_cloud_build.sh both     # both at once
#
# Set up once:
#   - GitHub CLI: `gh` on PATH, or %USERPROFILE%/.selfrc/gh/bin/gh.exe (or $GH), logged in with
#     `gh auth login --web --scopes workflow` (the user approves in the browser).
#   - Private repo <account>/selfrc-ios-build; its local clone is dist/ios-ci.
#     It holds only what the iOS build and check need (go.mod, controller/core,
#     ui, ios, internal/web/static, tools/ioscheck), never the rest of the project.
# Where GitHub needs a proxy: set HTTPS_PROXY, or put it on one line in
# ~/.selfrc/proxy (e.g. http://127.0.0.1:7890).
# tools/ioscheck/fixture.json is a recording of the phone screen and goes to
# GitHub with the rest: look through it first (tools/webkit/harness_chrome.mjs --frames).
set -eu
MODE="${1:-ipa}"
case "$MODE" in ipa|check|both) ;; *) echo "usage: $0 [ipa|check|both]" >&2; exit 2 ;; esac
cd "$(dirname "$0")/.."
ROOT=$(pwd)
if [ -z "${GH:-}" ]; then
  GH=gh
  [ -x "${USERPROFILE:-/nonexistent}/.selfrc/gh/bin/gh.exe" ] && GH="$USERPROFILE/.selfrc/gh/bin/gh.exe"
fi
PROXY="${HTTPS_PROXY:-}"
if [ -z "$PROXY" ] && [ -f "$HOME/.selfrc/proxy" ]; then PROXY=$(head -n 1 "$HOME/.selfrc/proxy" | tr -d '\r '); fi
if [ -n "$PROXY" ]; then export HTTPS_PROXY="$PROXY" HTTP_PROXY="$PROXY"; fi
S=dist/ios-ci
[ -d "$S/.git" ] || { echo "missing $S: see controller/ios/README.md" >&2; exit 1; }

# 1. Sync the subset and push.
rm -rf "$S/controller" "$S/internal" "$S/tools"
mkdir -p "$S/controller" "$S/internal/web" "$S/tools" "$S/.github/workflows"
cp go.mod go.sum THIRD_PARTY_NOTICES.txt "$S/"
if [ -f LICENSE ]; then cp LICENSE "$S/"; fi
cp -r controller/core controller/ui controller/ios "$S/controller/"
rm -rf "$S/controller/ios/build" "$S/controller/ios/SelfRC.xcodeproj"
cp -r internal/web/static "$S/internal/web/"
cp -r tools/ioscheck "$S/tools/"
cp controller/ios/github-actions-ios.yml "$S/.github/workflows/ios.yml"
cp controller/ios/github-actions-ioscheck.yml "$S/.github/workflows/ioscheck.yml"
cd "$S"
git add -A
if ! git diff --cached --quiet; then
  git -c user.name="SelfRC build" -c user.email="build@example.com" commit -q \
    -m "Sync from selfrc-module $(date +%Y-%m-%d)" \
    -m "Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
fi
git -c credential.helper= -c "credential.helper=!'$GH' auth git-credential" -c http.proxy="$PROXY" push -q origin main

# 2. Start the workflow(s) and find these runs (not older ones).
trigger() { # workflow file -> run id on stdout
  start=$(date -u +%Y-%m-%dT%H:%M:%SZ)
  "$GH" workflow run "$1" --ref main >&2
  for _ in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15; do
    sleep 3
    id=$("$GH" run list --workflow "$1" --limit 5 --json databaseId,createdAt \
      --jq "[.[] | select(.createdAt >= \"$start\")][0].databaseId // empty")
    [ -n "$id" ] && { echo "$id"; return 0; }
  done
  echo "the $1 run did not show up" >&2
  return 1
}
IPA_ID="" CHK_ID=""
[ "$MODE" = check ] || { IPA_ID=$(trigger ios.yml); echo "IPA run: $("$GH" run view "$IPA_ID" --json url --jq .url)"; }
[ "$MODE" = ipa ] || { CHK_ID=$(trigger ioscheck.yml); echo "check run: $("$GH" run view "$CHK_ID" --json url --jq .url)"; }
echo "(about 5-15 minutes)"

FAIL=0
# 3. The check: fetch results even when it failed (that is when they matter).
if [ -n "$CHK_ID" ]; then
  "$GH" run watch "$CHK_ID" --interval 20 --exit-status >/dev/null || { FAIL=1; echo "check run failed" >&2; }
  D="$ROOT/dist/ioscheck-ci-$CHK_ID"
  # One folder per job: ioscheck-duo (iPhone Duo, iOS 27), ioscheck-old (old iPhone, iOS 16.4/17 + 18).
  if "$GH" run download "$CHK_ID" -D "$D"; then
    for f in "$D"/*/devices.txt "$D"/*/summary.txt; do [ -f "$f" ] && { echo "--- ${f#$D/}"; cat "$f"; }; done
    # What the screen really showed (the harness can only read the page): needs Pillow here.
    python -I "$ROOT/tools/ioscheck/shots.py" "$D" || FAIL=1
    echo "check results: $D"
  fi
  [ "$FAIL" = 0 ] || "$GH" run view "$CHK_ID" --log-failed | tail -60
fi

# 4. The IPA.
if [ -n "$IPA_ID" ]; then
  if "$GH" run watch "$IPA_ID" --interval 20 --exit-status >/dev/null; then
    rm -rf ../ios-artifact
    "$GH" run download "$IPA_ID" -n SelfRC-Controller-iOS -D ../ios-artifact
    cp ../ios-artifact/*.ipa "$ROOT/dist/"
    ls -la "$ROOT"/dist/SelfRC-Controller-iOS-*.ipa
  else
    FAIL=1
    "$GH" run view "$IPA_ID" --log-failed | tail -60
  fi
fi
exit $FAIL
