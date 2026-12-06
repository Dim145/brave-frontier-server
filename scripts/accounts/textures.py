"""Textures of the "Account" button (patch --accounts), drawn here, without any image from the game.

Free font Liberation Sans Bold (Debian package fonts-liberation, SIL OFL license), image
docker/asm. The style imitates the menu labels: white text on a diffuse black halo, pressed
state grey and shifted by 2 pixels.

  docker run --rm -v "$PWD:/repo" bf-asm:accounts python -I scripts/accounts/textures.py

Writes to scripts/accounts/assets/ (versioned):
  menu_bf_account_btn1.png, menu_bf_account_btn2.png  180 x 156, like menu_googleplay_btn1/2.png
The patch adds them at the root of the APK's assets: CommonUtils::getTextureForResource looks
first in the downloaded files, then in the APK (BraveFrontierJNI.existsBundleFile, AssetManager.open).
"""
import sys
from pathlib import Path

from PIL import Image, ImageChops, ImageDraw, ImageFilter, ImageFont

FONT = '/usr/share/fonts/truetype/liberation/LiberationSans-Bold.ttf'
OUT = Path(__file__).resolve().parent / 'assets'
TEXTE = 'Account'


def text_mask(dims: tuple[int, int], text: str, body: int, dy: int = 0) -> Image.Image:
    """Mask (L) of the text centred in the image."""
    font = ImageFont.truetype(FONT, body)
    m = Image.new('L', dims, 0)
    d = ImageDraw.Draw(m)
    x0, y0, x1, y1 = d.textbbox((0, 0), text, font=font)
    x = (dims[0] - (x1 - x0)) // 2 - x0
    y = (dims[1] - (y1 - y0)) // 2 - y0 + dy
    d.text((x, y), text, font=font, fill=255)
    return m


def menu_label(grey: int, dy: int) -> Image.Image:
    """Menu label: text (grey level `grey`) on a black halo of about 12 pixels."""
    dims = (180, 156)
    text = text_mask(dims, TEXTE, 33, dy)
    # halo: the text widened then blurred, opacity capped around 210 like the game's labels
    halo = text.filter(ImageFilter.MaxFilter(7)).filter(ImageFilter.GaussianBlur(5))
    halo = halo.point(lambda v: min(210, int(v * 1.6)))
    alpha = ImageChops.lighter(halo, text)
    lum = text.point(lambda v: grey * v // 255)
    return Image.merge('LA', (lum, alpha))



def main() -> int:
    OUT.mkdir(parents=True, exist_ok=True)
    images = {
        'menu_bf_account_btn1.png': menu_label(255, 0),
        'menu_bf_account_btn2.png': menu_label(153, 2),
    }
    for name, im in images.items():
        # reproducible PNG: no metadata, fixed compression
        im.save(OUT / name, optimize=False, compress_level=9)
        print(f'{OUT / name} {im.size[0]}x{im.size[1]} {im.mode}')
    return 0


if __name__ == '__main__':
    sys.exit(main())
