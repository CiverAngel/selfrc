#!/bin/sh
# Build the iOS IPA and/or run the iOS simulator check on GitHub's macOS
# runners, in this project's own GitHub repository (free for public repos).
# Use it when you have no Mac; with a Mac, controller/ios/build.sh and check.sh
# do the same locally.
#
#   sh tools/ios_cloud_build.sh          # IPA -> dist/SelfRC-Controller-iOS-v<version>.ipa (unsigned)
#   sh tools/ios_cloud_build.sh check    # simulator check -> dist/ioscheck-ci-<run>/{ioscheck-duo,ioscheck-old}/ (summary.txt + screenshots)
#   sh tools/ios_cloud_build.sh both     # both at once
#
# GitHub builds what is on GitHub: commit and push first. The script refuses to
# run with uncommitted changes or unpushed commits.
#
# Set up once:
#   - GitHub CLI: `gh` on PATH, or %USERPROFILE%/.selfrc/gh/bin/gh.exe (or $GH), logged in with
#     `gh auth login --web --scopes workflow`.
#   - The repository is taken from `git remote get-url origin` (or set SELFRC_GH_REPO=owner/name).
#     The workflows are .github/workflows/ios.yml and ioscheck.yml.
# Where GitHub needs a proxy: set HTTPS_PROXY, or put it on one line in
# ~/.selfrc/proxy (e.g. http://127.0.0.1:7890).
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

# 1. Which repository and branch, and is everything pushed?
REPO="${SELFRC_GH_REPO:-}"
if [ -z "$REPO" ]; then
  REPO=$(git remote get-url origin | sed -E 's#^(https://github.com/|git@github.com:)##; s#\.git$##')
fi
BRANCH=$(git symbolic-ref --short HEAD)
if [ -n "$(git status --porcelain)" ]; then
  echo "uncommitted changes: commit and push first (GitHub builds what is on GitHub)" >&2
  git status --short >&2
  exit 1
fi
REMOTE_HEAD=$("$GH" api "repos/$REPO/commits/$BRANCH" --jq .sha 2>/dev/null || true)
if [ "$REMOTE_HEAD" != "$(git rev-parse HEAD)" ]; then
  echo "$BRANCH on GitHub ($REPO) is not this commit: push first" >&2
  exit 1
fi
echo "building $REPO@$BRANCH ($(git rev-parse --short HEAD))"

# 2. Start the workflow(s) and find these runs (not older ones).
trigger() { # workflow file -> run id on stdout
  start=$(date -u +%Y-%m-%dT%H:%M:%SZ)
  "$GH" workflow run "$1" --repo "$REPO" --ref "$BRANCH" >&2
  for _ in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15; do
    sleep 3
    id=$("$GH" run list --repo "$REPO" --workflow "$1" --limit 5 --json databaseId,createdAt \
      --jq "[.[] | select(.createdAt >= \"$start\")][0].databaseId // empty")
    [ -n "$id" ] && { echo "$id"; return 0; }
  done
  echo "the $1 run did not show up" >&2
  return 1
}
IPA_ID="" CHK_ID=""
[ "$MODE" = check ] || { IPA_ID=$(trigger ios.yml); echo "IPA run: $("$GH" run view "$IPA_ID" --repo "$REPO" --json url --jq .url)"; }
[ "$MODE" = ipa ] || { CHK_ID=$(trigger ioscheck.yml); echo "check run: $("$GH" run view "$CHK_ID" --repo "$REPO" --json url --jq .url)"; }
echo "(about 5-15 minutes)"

FAIL=0
# 3. The check: fetch results even when it failed (that is when they matter).
if [ -n "$CHK_ID" ]; then
  "$GH" run watch "$CHK_ID" --repo "$REPO" --interval 20 --exit-status >/dev/null || { FAIL=1; echo "check run failed" >&2; }
  D="$ROOT/dist/ioscheck-ci-$CHK_ID"
  # One folder per job: ioscheck-duo (iPhone Duo, iOS 27), ioscheck-old (old iPhone, iOS 16.4/17 + 18).
  if "$GH" run download "$CHK_ID" --repo "$REPO" -D "$D"; then
    for f in "$D"/*/devices.txt "$D"/*/summary.txt; do [ -f "$f" ] && { echo "--- ${f#$D/}"; cat "$f"; }; done
    # What the screen really showed (the harness can only read the page): needs Pillow here.
    python -I "$ROOT/tools/ioscheck/shots.py" "$D" || FAIL=1
    echo "check results: $D"
  fi
  [ "$FAIL" = 0 ] || "$GH" run view "$CHK_ID" --repo "$REPO" --log-failed | tail -60
fi

# 4. The IPA.
if [ -n "$IPA_ID" ]; then
  if "$GH" run watch "$IPA_ID" --repo "$REPO" --interval 20 --exit-status >/dev/null; then
    A="$ROOT/dist/ios-artifact-$IPA_ID"
    "$GH" run download "$IPA_ID" --repo "$REPO" -n SelfRC-Controller-iOS -D "$A"
    cp "$A"/*.ipa "$ROOT/dist/"
    ls -la "$ROOT"/dist/SelfRC-Controller-iOS-*.ipa
  else
    FAIL=1
    "$GH" run view "$IPA_ID" --repo "$REPO" --log-failed | tail -60
  fi
fi
exit $FAIL
