"""Summarise iOS check results: one line per event, and a line whenever the
player's visible state changes (size, veil, paused, readyState).

    python3 tools/ioscheck/summary.py build/check
Exits 1 if a run shows a problem (no picture, picture never reached 720p,
a veil still up at the end, page errors, the top bar under the status bar / Dynamic Island).
"""
import glob
import json
import os
import sys


def check(path):
    name = os.path.splitext(os.path.basename(path))[0]
    rows = []
    for line in open(path, encoding="utf-8"):
        try:
            rows.append(json.loads(line))
        except ValueError:
            pass
    rows.sort(key=lambda r: r.get("at", 0))
    print("=== %s (%d reports)" % (name, len(rows)))
    if name.startswith("probe"):  # tools/ioscheck/probe.js: information, not pass / fail
        for r in rows:
            if r.get("ev") == "probe":
                print("  %-22s supported=%-5s sent=%-3s out=%-3s firstLum=%-4s lastLum=%-4s %s" % (
                    r.get("name"), r.get("supported"), r.get("sent"), r.get("outputs"), r.get("firstLum"), r.get("lastLum"),
                    "; ".join(r.get("errors") or []) or r.get("crash") or ""))
            else:
                print("  %s %s" % (r.get("ev"), r.get("ua", "")))
        print("  RESULT: OK (probe, information only)")
        return True
    last = None
    problems = []
    sizes = set()
    for r in rows:
        if "ev" in r:
            print("  %6d  %s %s" % (r["at"], r["ev"], json.dumps({k: v for k, v in r.items() if k not in ("ev", "at")}, ensure_ascii=False)))
            if r["ev"] in ("error", "rejection"):
                problems.append("page error: " + r.get("msg", ""))
            continue
        if r.get("vw"):
            sizes.add((r["vw"], r["vh"]))
        t = r.get("top") or [0, None]
        if t[1] is not None and t[1] < t[0] - 1 and not any(p.startswith("top bar") for p in problems):
            problems.append("top bar at y=%s is under the status bar / Dynamic Island (safe area %s)" % (t[1], t[0]))
        key = (r.get("vw"), r.get("vh"), r.get("veil"), r.get("paused"), r.get("rs"), r.get("tierTab"), str(r.get("ctlBtn")), str(r.get("top")), r.get("err"), str(r.get("over")), r.get("gap"), str(r.get("sa")), str(r.get("into")), r.get("side"), str(r.get("hit")))
        if key != last:
            print("  %6d  %sx%s rs=%s paused=%s ct=%s buf=%s frames=%s veil=%r ctlBtn=%s top=%s tab=%s ms=%s vp=%s%s%s" % (
                r["at"], r.get("vw"), r.get("vh"), r.get("rs"), r.get("paused"), r.get("ct"), r.get("buf"),
                r.get("frames"), r.get("veil"), r.get("ctlBtn"), r.get("top"), r.get("tierTab"), r.get("ms"), r.get("vp"),
                " over=%s" % r["over"] if r.get("over") else "", " err=%r" % r["err"] if r.get("err") else "")
                + (" lum=%s" % r["lum"] if r.get("lum") is not None else "")
                + (" gap=%s" % r["gap"] if r.get("gap") is not None else "")
                + (" sa=%s" % r["sa"] if r.get("sa") and any(r["sa"]) else "")
                + (" INTO-SAFE-AREA=%s" % r["into"] if r.get("into") else "")
                + (" keys=right" if r.get("side") else "")
                + (" OVERLAP=%s" % r["hit"] if r.get("hit") else ""))
            last = key
    probes = [r for r in rows if "ev" not in r]
    if not probes:
        problems.append("no reports at all")
    else:
        end = probes[-1]
        if not sizes:
            problems.append("never showed a picture")
        if end.get("box") and end["box"][2] < 50:
            problems.append("the picture box is not on screen (%s)" % end["box"])
        if (720, 1600) not in sizes:
            problems.append("never reached 720p (sizes seen: %s)" % sorted(sizes))
        # The fixture's last part is a white settings page: a black picture is a failure
        # even when frames keep coming (iOS 16.4 decoded 720p to black, 2026-12-12).
        if end.get("lum") is not None and end["lum"] < 40:
            problems.append("picture is black (brightness %s of 255)" % end["lum"])
        if end.get("veil"):
            problems.append("veil still up at the end: %r" % end["veil"])
        if end.get("paused"):
            problems.append("video paused at the end")
        # Phone layout (<= 760 wide) hides the controls behind that button;
        # the wide layout shows them all and has no button.
        if end.get("ctlBtn") in ("missing", "hidden") and (end.get("vp") or [0])[0] <= 760:
            problems.append("show-controls button not visible")
        # Bars shown, picture limited by height: it should reach down to ~16px above the bar
        # (keys on the right: ~8px above the bottom edge).
        if end.get("gap") is not None and end["gap"] > 40:
            problems.append("%spx of empty space between the picture and the bottom bar" % end["gap"])
        # Nothing may stick out below the screen (the picture's bottom got cut off on short wide screens).
        if end.get("over"):
            problems.append("page taller than the screen by %spx: %s" % (end["over"][0], end["over"][1]))
        # Nothing may reach into a side safe area at any moment (the sheet is only open mid-run):
        # the iPhone Duo's camera column, the Dynamic Island of an iPhone held sideways.
        hit = sorted({x for r in probes for x in (r.get("hit") or [])})
        if hit:
            problems.append("pieces cover each other: %s" % ", ".join(hit))
        into = sorted({x for r in probes for x in (r.get("into") or [])})
        if into:
            problems.append("reaches into the side safe area: %s" % ", ".join(into))
    print("  RESULT: " + ("OK" if not problems else "; ".join(problems)))
    return not problems


def main():
    d = sys.argv[1] if len(sys.argv) > 1 else "build/check"
    files = sorted(glob.glob(os.path.join(d, "*.jsonl")))
    if not files:
        print("no results in", d)
        return 1
    ok = all([check(f) for f in files])
    return 0 if ok else 1


if __name__ == "__main__":
    sys.exit(main())
