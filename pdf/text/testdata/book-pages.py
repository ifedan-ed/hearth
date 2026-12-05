#!/usr/bin/env python3
"""book-pages.pdf from indented-book.pdf: the same page four times, with
the page boxes and turns a printed book's file has, for the browser tests
of editing in place (web/e2e/pdf-book.spec.ts): an edit may not move
anything on a page whose shown part does not start at the file's origin
or that is shown turned.

  1  an odd page: a media box that starts left of and below the origin,
     cropped with the binding's margin on the left
  2  an even page: the same media box, the margin on the right
  3  shown turned a quarter (/Rotate 90)
  4  shown turned three quarters (/Rotate 270) and cropped as page 1

  python3 book-pages.py indented-book.pdf ../../../web/e2e/fixtures/book-pages.pdf   (pypdf)
"""
import sys

from pypdf import PdfReader, PdfWriter
from pypdf.generic import ArrayObject, FloatObject, NameObject, NumberObject

MEDIA = [-36, -24, 586, 764]
ODD = [-24, 0, 550, 740]
EVEN = [0, 0, 574, 740]
# (media box, crop box, turn) per page; None keeps the source's.
PAGES = [(MEDIA, ODD, 0), (MEDIA, EVEN, 0), (None, None, 90), (MEDIA, ODD, 270)]


def box(v):
    return ArrayObject(FloatObject(x) for x in v)


def main(src, dst):
    out = PdfWriter()
    for media, crop, turn in PAGES:
        # A fresh read for each copy: every page keeps its own objects.
        page = out.add_page(PdfReader(src).pages[0])
        if media:
            page[NameObject("/MediaBox")] = box(media)
            page[NameObject("/CropBox")] = box(crop)
        if turn:
            page[NameObject("/Rotate")] = NumberObject(turn)
    # The same bytes on every run.
    out.add_metadata({"/Producer": "book-pages.py"})
    out._ID = None
    with open(dst, "wb") as f:
        out.write(f)


if __name__ == "__main__":
    main(sys.argv[1], sys.argv[2])
