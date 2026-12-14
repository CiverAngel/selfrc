"""Draw the iOS app icon (1024x1024 PNG, no alpha) from the SelfRC logo.

    python -I tools/make_ios_icon.py

Same glyph as the web i-logo symbol and Android's ic_launcher_fg.xml: a phone
with two signal arcs, 24-grid line art with stroke 1.7, white on ink. iOS
rounds the corners itself, so the PNG is a plain square.
"""
import math
import os

from PIL import Image, ImageDraw

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
OUT = os.path.join(ROOT, "controller", "ios", "SelfRC", "Assets.xcassets", "AppIcon.appiconset", "AppIcon.png")

SIZE = 1024
SS = 4  # supersampling
N = SIZE * SS
UNIT = 30 * SS  # pixels per 24-grid unit: the glyph spans about 54% of the icon
STROKE = 1.7 * UNIT
TOP, BOTTOM = (0x2C, 0x2C, 0x30), (0x16, 0x16, 0x18)  # ink, lit softly from above


def pt(x, y):
    return (N / 2 + (x - 12) * UNIT, N / 2 + (y - 12) * UNIT)


def dot(d, p):
    r = STROKE / 2
    d.ellipse((p[0] - r, p[1] - r, p[0] + r, p[1] + r), fill="white")


def polyline(d, pts):
    d.line(pts, fill="white", width=round(STROKE), joint="curve")
    dot(d, pts[0])
    dot(d, pts[-1])


def arc(d, p1, p2, r, toward):
    """Circular arc p1 -> p2 (grid units), centre on the side of `toward`."""
    mx, my = (p1[0] + p2[0]) / 2, (p1[1] + p2[1]) / 2
    dx, dy = p2[0] - p1[0], p2[1] - p1[1]
    half = math.hypot(dx, dy) / 2
    h = math.sqrt(r * r - half * half)
    nx, ny = -dy / (2 * half), dx / (2 * half)
    c = (mx + nx * h, my + ny * h)
    if (c[0] - toward[0]) ** 2 + (c[1] - toward[1]) ** 2 > (mx - nx * h - toward[0]) ** 2 + (my - ny * h - toward[1]) ** 2:
        c = (mx - nx * h, my - ny * h)
    a1 = math.atan2(p1[1] - c[1], p1[0] - c[0])
    a2 = math.atan2(p2[1] - c[1], p2[0] - c[0])
    da = (a2 - a1 + math.pi) % (2 * math.pi) - math.pi  # the short way round
    # Stamp round dots densely along the arc: a clean stroke with round caps
    # (PIL's wide polylines leave slivers between short segments).
    steps = max(2, int(abs(da) * r * UNIT))
    for i in range(steps + 1):
        a = a1 + da * i / steps
        dot(d, pt(c[0] + r * math.cos(a), c[1] + r * math.sin(a)))


def main():
    img = Image.new("RGB", (N, N))
    px = img.load()
    for y in range(N):
        t = y / (N - 1)
        row = tuple(round(TOP[i] + (BOTTOM[i] - TOP[i]) * t) for i in range(3))
        for x in range(N):
            px[x, y] = row
    d = ImageDraw.Draw(img)

    # Phone body: rounded rect (6.5, 2.8)-(17.5, 21.2), radius 3, stroke centred on the path.
    w = STROKE / 2
    x0, y0 = pt(6.5, 2.8)
    x1, y1 = pt(17.5, 21.2)
    d.rounded_rectangle((x0 - w, y0 - w, x1 + w, y1 + w), radius=3 * UNIT + w, outline="white", width=round(STROKE))
    # Home bar.
    polyline(d, [pt(10.5, 17.6), pt(13.5, 17.6)])
    # Signal arcs, radius 9, bowing away from the phone.
    arc(d, (3, 9.5), (5, 5.9), 9, toward=(12, 12))
    arc(d, (21, 9.5), (19, 5.9), 9, toward=(12, 12))

    img = img.resize((SIZE, SIZE), Image.LANCZOS)
    os.makedirs(os.path.dirname(OUT), exist_ok=True)
    img.save(OUT, optimize=True)
    print("wrote", os.path.relpath(OUT, ROOT))


if __name__ == "__main__":
    main()
