#!/usr/bin/env python3
"""Makes the small pictures internal/imageops's tests read: generated,
never anyone's photos. Committed with this script; run again only to
change them:

    python3 -I internal/imageops/testdata/make.py

Needs Pillow, and ImageMagick with libheif for the HEIC and AVIF files.
"""
import io
import os
import struct
import subprocess
import zlib

from PIL import Image, ImageDraw
from PIL.TiffImagePlugin import IFDRational

HERE = os.path.dirname(os.path.abspath(__file__))


def out(name):
    return os.path.join(HERE, name)


def scene(w=64, h=48):
    """Four coloured quarters with a white dot top left, so turns and
    flips are visible in the pixels."""
    img = Image.new("RGB", (w, h))
    d = ImageDraw.Draw(img)
    d.rectangle([0, 0, w // 2 - 1, h // 2 - 1], fill=(220, 30, 30))
    d.rectangle([w // 2, 0, w - 1, h // 2 - 1], fill=(30, 200, 30))
    d.rectangle([0, h // 2, w // 2 - 1, h - 1], fill=(30, 30, 220))
    d.rectangle([w // 2, h // 2, w - 1, h - 1], fill=(230, 230, 30))
    d.rectangle([2, 2, 5, 5], fill=(255, 255, 255))
    return img


def exif(orientation=1, gps=True):
    ex = Image.Exif()
    ex[0x010F] = "Hearth"
    ex[0x0110] = "Test Camera"
    ex[0x0112] = orientation
    sub = ex.get_ifd(0x8769)
    sub[0x9003] = "2026:11:24 10:20:30"
    sub[0x829A] = IFDRational(1, 250)  # ExposureTime
    sub[0x829D] = IFDRational(28, 10)  # FNumber
    sub[0x8827] = 200        # ISO
    if gps:
        g = ex.get_ifd(0x8825)
        g[1], g[2] = "N", (IFDRational(6), IFDRational(27), IFDRational(0))
        g[3], g[4] = "E", (IFDRational(3), IFDRational(23), IFDRational(0))
    return ex


def main():
    s = scene()
    s.save(out("camera.jpg"), quality=92, exif=exif(), icc_profile=srgb_icc())
    # Stored sideways, as a phone held upright writes it: 48 x 64 shown.
    s.save(out("sideways.jpg"), quality=92, exif=exif(orientation=6, gps=False))
    rgba = s.convert("RGBA")
    rgba.putpixel((60, 40), (0, 0, 0, 0))
    rgba.save(out("alpha.png"))
    s.save(out("scene.webp"), quality=90)
    s.save(out("scene.tiff"))
    s.save(out("scene.bmp"))
    frames = [scene(), scene().transpose(Image.FLIP_LEFT_RIGHT)]
    frames[0].save(out("animated.gif"), save_all=True, append_images=frames[1:], duration=200, loop=0)
    s.convert("CMYK").save(out("cmyk.jpg"), quality=92)
    data = open(out("camera.jpg"), "rb").read()
    open(out("truncated.jpg"), "wb").write(data[: len(data) // 2])
    # A PNG whose header claims 100000 x 100000 (40 GB decoded).
    open(out("bomb.png"), "wb").write(png_bomb(100000, 100000))
    for ext in ("heic", "avif"):
        subprocess.run(["magick", out("camera.jpg"), "-quality", "90", out("scene." + ext)], check=True)
    open(out("notapicture.jpg"), "wb").write(b"%PDF-1.4 not a picture")
    p3()


def p3():
    """A picture tagged Display P3, as an iPhone writes them: its numbers
    mean more saturated colours than the same numbers in sRGB. Made alone
    with `make.py p3`."""
    scene().save(out("p3.jpg"), quality=92, icc_profile=p3_icc())


def p3_icc():
    """Display P3 as an ICC v2 matrix and curve profile, built by hand
    (Pillow makes only sRGB, Lab and XYZ): P3's primaries adapted to D50
    (Bradford), sRGB's curve as a parametric curve, as Apple's own
    profile has."""
    def s15(v):
        return struct.pack(">i", round(v * 65536))

    def xyz(x, y, z):
        return b"XYZ \0\0\0\0" + s15(x) + s15(y) + s15(z)

    para = b"para\0\0\0\0" + struct.pack(">HH", 3, 0) + b"".join(s15(v) for v in (2.4, 1 / 1.055, 0.055 / 1.055, 1 / 12.92, 0.04045))
    name = b"Display P3 (test)"
    desc = b"desc\0\0\0\0" + struct.pack(">I", len(name) + 1) + name + b"\0" + b"\0" * 8 + b"\0\0\0" + b"\0" * 67
    tags = [
        (b"desc", desc),
        (b"wtpt", xyz(0.9642, 1.0, 0.8249)),
        (b"rXYZ", xyz(0.5151, 0.2412, -0.0011)),
        (b"gXYZ", xyz(0.2920, 0.6922, 0.0419)),
        (b"bXYZ", xyz(0.1571, 0.0666, 0.7841)),
        (b"rTRC", para), (b"gTRC", para), (b"bTRC", para),
        (b"cprt", b"text\0\0\0\0Public domain\0"),
    ]
    table_len = 4 + 12 * len(tags)
    off = 128 + table_len
    table, body = struct.pack(">I", len(tags)), b""
    for sig, data in tags:
        while (off + len(body)) % 4:
            body += b"\0"
        table += sig + struct.pack(">II", off + len(body), len(data))
        body += data
    size = 128 + table_len + len(body)
    head = struct.pack(">I", size) + b"\0\0\0\0" + struct.pack(">I", 0x02100000) + b"mntrRGB XYZ " + b"\0" * 12 + b"acsp" + b"\0" * 24 + struct.pack(">I", 0) + s15(0.9642) + s15(1.0) + s15(0.8249) + b"\0" * 48
    assert len(head) == 128, len(head)
    return head + table + body


def srgb_icc():
    from PIL import ImageCms
    return ImageCms.ImageCmsProfile(ImageCms.createProfile("sRGB")).tobytes()


def png_bomb(w, h):
    def chunk(kind, body):
        return struct.pack(">I", len(body)) + kind + body + struct.pack(">I", zlib.crc32(kind + body) & 0xFFFFFFFF)
    raw = zlib.compress(b"\0" * 1024)
    return b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", w, h, 8, 2, 0, 0, 0)) + chunk(b"IDAT", raw) + chunk(b"IEND", b"")


if __name__ == "__main__":
    import sys
    p3() if sys.argv[1:] == ["p3"] else main()
