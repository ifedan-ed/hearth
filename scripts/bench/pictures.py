#!/usr/bin/env python3
"""Makes the pictures Hearth's picture engine is measured on
(docs/performance.md, "Pictures"): generated, never anyone's photos.

    python3 -I scripts/bench/pictures.py <folder>

Writes photo-12mp.jpg (4000 x 3000) and photo-50mp.jpg (8660 x 5773):
a smooth random field with fine noise, which compresses like a photo,
with EXIF (camera, date, a place, orientation 6, as a phone writes);
photo-12mp.png; photo-12mp.heic and photo-12mp.avif when ImageMagick has
libheif. Needs Pillow and numpy-free Python only; ImageMagick for HEIC.
"""
import os
import random
import subprocess
import sys

from PIL import Image, ImageFilter


def photo(w, h, seed):
    """A photo-like picture: blurred colour blocks plus grain."""
    rnd = random.Random(seed)
    small = Image.new("RGB", (w // 64, h // 64))
    small.putdata([(rnd.randrange(256), rnd.randrange(256), rnd.randrange(256)) for _ in range(small.width * small.height)])
    img = small.resize((w, h), Image.BICUBIC).filter(ImageFilter.GaussianBlur(3))
    noise = Image.effect_noise((w, h), 24).convert("RGB")
    return Image.blend(img, noise, 0.12)


def exif_for(img):
    ex = img.getexif()
    ex[0x010F] = "Generated"  # Make
    ex[0x0110] = "Bench Camera"  # Model
    ex[0x0112] = 6  # Orientation: turned right
    ex[0x0132] = "2026:11:24 10:20:30"
    exif = ex.get_ifd(0x8769)
    exif[0x9003] = "2026:11:24 10:20:30"  # DateTimeOriginal
    gps = ex.get_ifd(0x8825)
    gps[1], gps[2] = "N", (6.0, 27.0, 0.0)
    gps[3], gps[4] = "E", (3.0, 23.0, 0.0)
    return ex


def main(out):
    os.makedirs(out, exist_ok=True)
    for name, (w, h) in {"photo-12mp": (4000, 3000), "photo-50mp": (8660, 5773)}.items():
        img = photo(w, h, len(name))
        img.save(os.path.join(out, name + ".jpg"), quality=90, exif=exif_for(img))
        if name == "photo-12mp":
            img.save(os.path.join(out, name + ".png"))
            for ext in ("heic", "avif"):
                subprocess.run(["magick", os.path.join(out, name + ".jpg"), "-quality", "80", os.path.join(out, name + "." + ext)], check=False)
    print("written to", out)


if __name__ == "__main__":
    main(sys.argv[1])
