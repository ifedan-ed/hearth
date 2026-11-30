"""The photo design's serif (web/src/screens/signin/fonts): Source Serif 4
cut down to what the instance's name and one heading need.

    python3 scripts/signin-font/subset.py source-serif-4-latin-opsz-normal.woff2

The input is the Latin part of the variable font as Fontsource 5.3
publishes it (@fontsource-variable/source-serif-4, files/). Out comes one
static face: weight 600, the display optical size (48), Basic Latin,
Latin-1 and a few marks. Other characters (a name in another script) fall
back to the system's serif through the stylesheet's unicode-range.
Needs fontTools with brotli.
"""
import os
import sys

from fontTools import subset
from fontTools.ttLib import TTFont
from fontTools.varLib import instancer

UNICODES = "U+0020-007E,U+00A0-00FF,U+2013,U+2014,U+2018,U+2019,U+201C,U+201D,U+2022,U+2026"
OUT = os.path.join(os.path.dirname(__file__), "../../web/src/screens/signin/fonts/source-serif-4-display.woff2")

font = TTFont(sys.argv[1])
opts = subset.Options()
opts.flavor = "woff2"
opts.layout_features = ["kern", "liga", "calt", "lnum", "case", "ccmp", "locl", "mark", "mkmk"]
opts.name_IDs = [1, 2, 4, 6, 13, 14]
opts.notdef_outline = True
cut = subset.Subsetter(opts)
cut.populate(unicodes=subset.parse_unicodes(UNICODES))
cut.subset(font)
# Subset first, then pin the axes: the other order trips over the
# variation tables of glyphs already gone.
font = instancer.instantiateVariableFont(font, {"wght": 600, "opsz": 48})
font.flavor = "woff2"
font.save(OUT)
print(os.path.getsize(sys.argv[1]), "->", os.path.getsize(OUT), "bytes")
