"""What the simulator screen really showed, from the check's screenshots.

harness.js can only read the picture back from the page. On iOS 16.4 the canvas
held the right picture while the screen kept showing black (2026-12-12), which
only a screenshot shows. So after tools/ios_cloud_build.sh downloads the
results, this looks at every *-4-720p.png (16 s in, bars shown, sheet closed):
the middle of the screen is the picture there, and the fixture ends on a white
settings page, so a dark middle means a black picture on screen. A screen
of one colour means nothing was drawn at all.

    python -I tools/ioscheck/shots.py dist/ioscheck-ci-<run>

Exit code 1 when a picture is black or the screen blank. Needs Pillow; without it, it says so and
passes (the check's own summary still runs).
"""
import glob
import os
import sys

try:
    from PIL import Image, ImageStat
except ImportError:
    print("shots: no Pillow here, screenshots not checked")
    sys.exit(0)

root = sys.argv[1] if len(sys.argv) > 1 else "."
bad = 0
for f in sorted(glob.glob(os.path.join(root, "**", "*-4-720p.png"), recursive=True)):
    im = Image.open(f).convert("L")
    w, h = im.size
    mid = ImageStat.Stat(im.crop((int(w * .4), int(h * .35), int(w * .6), int(h * .55)))).mean[0]
    flat = ImageStat.Stat(im).stddev[0] < 3 if im.getextrema()[0] != im.getextrema()[1] else True
    black = mid < 30
    bad += black or flat
    print("shots: %-28s middle brightness %3d of 255%s" % (os.path.basename(f), mid,
          "  <-- BLACK PICTURE ON SCREEN" if black else "  <-- BLANK SCREEN (one colour)" if flat else ""))
print("shots: RESULT: %s" % ("FAIL, %d black or blank" % bad if bad else "OK"))
sys.exit(1 if bad else 0)
