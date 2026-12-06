"""Images for the "Rare Summon: New Heroes" gate (scripts/obtain.py), made in Docker.

No original banner fits (no "new units" gate and no EU units in the dump
or the layers): both images are composed from the artworks of the units in the pool
(unit_ills_full_<id>.png from the content layers given by --layer, then from the dump; original game
files), in the style of the existing images:

  top_banner_new_heroes_2026.png      rail tile, 600 × 440, palette PNG with transparency,
                                      like top_banner_EU_Odin_2020.png: gold frame, burst
                                      background, units, title in gold letters;
  gacha_rare_bg_img_new_heroes_2026c.png  gate background, 640 × 632, palette PNG with
                                      transparency, like gacha_rare_bg_img_20170118_R_New.png:
                                      orange bursts fading towards the edges, gold circle,
                                      units, title in the center, "5 per Summon" at the bottom left.

Font: Fira Sans Black (fontsource, OFL license), given by --font.

Usage (Pillow in a python:3.13-alpine container, installed in a folder outside the repository; output
folder created on the host):
  docker run --rm -v <pillow>:/deps:ro -e PYTHONPATH=/deps -v "$PWD/data:/repo/data" -v <fonts>:/f:ro \\
      -w /repo -i python:3.13-alpine python3 -I - --font /f/fira-sans-latin-900-italic.woff \\
      --layer data/game/layers/bflegacy-YYYY-MM-DD \\
      --out data/game/layers/obtain-YYYY-MM-DD/content/gacha < scripts/obtain_image.py
(-I ignores PYTHONPATH: pass "python3 -s -" instead or add /deps to sys.path, see below.)
--layer (required, one per layer, in serving order): the folder of a layer, from which
content/unit/img is read; --dump (data/game/assets by default) is read last. The units shown
(UNITS_TILE, UNITS_BACKGROUND) must have their artwork in one of these roots.
"""
import argparse
import math
import sys
from pathlib import Path

sys.path.insert(0, '/deps')
from PIL import Image, ImageDraw, ImageFilter, ImageFont  # noqa: E402

LAYERS = []  # artwork folders, in serving order (main: --layer, then --dump)

# Units shown: Omni units and a 7★ from the pool (or from their evolution line).
UNITS_TILE = [(760247, 0.36, (300, -20)), (750247, 0.36, (150, -40)), (750257, 0.38, (330, 70))]
UNITS_BACKGROUND = [(750247, 0.30, (20, 60)), (760247, 0.30, (300, 50)), (720257, 0.27, (30, 250)),
               (730217, 0.28, (370, 250)), (750257, 0.36, (150, 190))]


def illustration(uid):
    for c in LAYERS:
        p = c / f'unit_ills_full_{uid}.png'
        if p.exists():
            return Image.open(p).convert('RGBA')
    sys.exit(f'artwork of {uid} not found')


def burst(w, h, center, radii=36, c1=(255, 247, 214), c2=(255, 150, 40)):
    """A burst background: alternating rays around the center, lighter in the middle."""
    im = Image.new('RGBA', (w, h), c2 + (255,))
    d = ImageDraw.Draw(im)
    cx, cy = center
    big = max(w, h) * 2
    for i in range(radii):
        a0 = 2 * math.pi * i / radii
        a1 = a0 + math.pi / radii
        d.polygon([(cx, cy), (cx + big * math.cos(a0), cy + big * math.sin(a0)),
                   (cx + big * math.cos(a1), cy + big * math.sin(a1))], fill=(255, 196, 90, 255))
    halo = Image.new('L', (w, h), 0)
    hd = ImageDraw.Draw(halo)
    for r in range(int(max(w, h) * 0.75), 0, -4):
        v = int(255 * max(0.0, 1 - r / (max(w, h) * 0.75)) ** 1.4)
        hd.ellipse([cx - r, cy - r, cx + r, cy + r], fill=v)
    blanc = Image.new('RGBA', (w, h), c1 + (255,))
    return Image.composite(blanc, im, halo).filter(ImageFilter.GaussianBlur(1.5))


def pose(background, uid, scale, xy):
    ill = illustration(uid)
    ill = ill.resize((int(ill.width * scale), int(ill.height * scale)), Image.LANCZOS)
    shadow = Image.new('RGBA', ill.size, (60, 20, 0, 0))
    shadow.putalpha(ill.getchannel('A').point(lambda a: a * 0.45))
    shadow = shadow.filter(ImageFilter.GaussianBlur(6))
    background.alpha_composite(shadow, (xy[0] + 6, xy[1] + 8))
    background.alpha_composite(ill, xy)


def title(background, text, font, size, center, outline=7):
    """Gold letters (vertical gradient), dark brown outline, drop shadow: the style of the titles."""
    f = ImageFont.truetype(font, size)
    x0, y0, x1, y1 = f.getbbox(text, stroke_width=outline)
    w, h = x1 - x0 + 20, y1 - y0 + 20
    mask = Image.new('L', (w, h), 0)
    ImageDraw.Draw(mask).text((10 - x0, 10 - y0), text, font=f, fill=255)
    bord = Image.new('L', (w, h), 0)
    ImageDraw.Draw(bord).text((10 - x0, 10 - y0), text, font=f, fill=255, stroke_width=outline, stroke_fill=255)
    degrade = Image.new('RGBA', (w, h))
    dd = ImageDraw.Draw(degrade)
    for y in range(h):
        t = y / max(1, h - 1)
        if t < 0.5:
            c = tuple(int(a + (b - a) * t * 2) for a, b in zip((255, 252, 220), (255, 214, 64)))
        else:
            c = tuple(int(a + (b - a) * (t - 0.5) * 2) for a, b in zip((255, 214, 64), (214, 120, 10)))
        dd.line([(0, y), (w, y)], fill=c + (255,))
    overlay_layer = Image.new('RGBA', (w, h), (0, 0, 0, 0))
    shadow = Image.new('RGBA', (w, h), (30, 10, 0, 255))
    overlay_layer.paste(shadow, (0, 0), bord.filter(ImageFilter.GaussianBlur(3)))
    brown = Image.new('RGBA', (w, h), (70, 28, 4, 255))
    overlay_layer.paste(brown, (0, 0), bord)
    overlay_layer.paste(degrade, (0, 0), mask)
    background.alpha_composite(overlay_layer, (int(center[0] - w / 2), int(center[1] - h / 2)))


def palette(im):
    """8-bit palette PNG with transparency, like the images of the dump."""
    return im.quantize(colors=256, method=Image.Quantize.FASTOCTREE, dither=Image.Dither.FLOYDSTEINBERG)


def tile(font):
    w, h = 600, 440
    im = burst(w, h, (430, 200))
    for uid, e, xy in UNITS_TILE:
        pose(im, uid, e, xy)
    title(im, 'NEW', font, 112, (170, 205), 8)
    title(im, 'HEROES', font, 104, (200, 305), 8)
    # Gold frame, like the featured tiles; transparent rounded corners.
    d = ImageDraw.Draw(im)
    for i, c in enumerate([(120, 70, 10), (255, 226, 120), (200, 140, 30), (255, 240, 170), (150, 90, 15)]):
        d.rounded_rectangle([i, i, w - 1 - i, h - 1 - i], radius=18 - i, outline=c + (255,), width=1)
    mask = Image.new('L', (w, h), 0)
    ImageDraw.Draw(mask).rounded_rectangle([0, 0, w - 1, h - 1], radius=18, fill=255)
    im.putalpha(Image.composite(im.getchannel('A'), Image.new('L', (w, h), 0), mask))
    return palette(im)


def background(font):
    w, h = 640, 632
    im = burst(w, h, (320, 300))
    d = ImageDraw.Draw(im)
    for r, c in [(250, (255, 220, 120, 255)), (232, (255, 240, 190, 255)), (190, (255, 214, 90, 255))]:
        d.ellipse([320 - r, 520 - r * 0.28, 320 + r, 520 + r * 0.28], outline=c, width=3)
    # Transparent edges, like the backgrounds of the rare gates: only the background fades.
    mask = Image.new('L', (w, h), 0)
    md = ImageDraw.Draw(mask)
    for r in range(340, 0, -3):
        v = int(255 * min(1.0, (340 - r) / 60))
        md.ellipse([320 - r * 1.05, 300 - r, 320 + r * 1.05, 300 + r], fill=v)
    im.putalpha(mask.filter(ImageFilter.GaussianBlur(8)))
    # Then the units and the text, opaque.
    for uid, e, xy in UNITS_BACKGROUND:
        pose(im, uid, e, xy)
    title(im, 'New Heroes Summon', font, 58, (320, 175), 6)
    title(im, '5', font, 64, (40, 440), 6)
    # The gem: a cut diamond, blue and purple.
    g = [(78, 420), (112, 420), (124, 434), (95, 466), (66, 434)]
    d = ImageDraw.Draw(im)
    d.polygon(g, fill=(90, 200, 255, 255), outline=(40, 30, 120, 255))
    d.polygon([(78, 420), (95, 434), (66, 434)], fill=(170, 235, 255, 255))
    d.polygon([(112, 420), (124, 434), (95, 434)], fill=(150, 110, 250, 255))
    d.line(g + [g[0]], fill=(40, 30, 120, 255), width=3)
    title(im, 'per', font, 34, (155, 440), 5)
    title(im, 'Summon', font, 38, (92, 478), 5)
    return palette(im)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('--font', required=True)
    ap.add_argument('--out', type=Path, required=True)
    ap.add_argument('--layer', type=Path, action='append', required=True,
                    help='folder of a content layer (read: content/unit/img), in serving order')
    ap.add_argument('--dump', type=Path, default=Path('data/game/assets'), help='the dump, read last')
    a = ap.parse_args()
    LAYERS[:] = [c / 'content/unit/img' for c in a.layer] + [a.dump / 'content/unit/img']
    a.out.mkdir(parents=True, exist_ok=True)
    t = tile(a.font)
    t.save(a.out / 'top_banner_new_heroes_2026.png', optimize=True)
    f = background(a.font)
    f.save(a.out / 'gacha_rare_bg_img_new_heroes_2026c.png', optimize=True)
    for n in ('top_banner_new_heroes_2026.png', 'gacha_rare_bg_img_new_heroes_2026c.png'):
        im = Image.open(a.out / n)
        print(n, im.size, im.mode, 'transparency' if 'transparency' in im.info else 'opaque')


if __name__ == '__main__':
    main()
