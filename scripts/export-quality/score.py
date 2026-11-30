"""Scores one PDF-to-Word export: how much of a perfect export it holds.

    python3 -I score.py IN.pdf OUT.docx [SOURCE.docx|SOURCE.pptx|TRUTH.txt]

Prints one JSON object with each check's score from 0 to 1 (null when the
check does not apply to this file) and the mean of those that apply.

What a perfect export holds is read from the file the PDF was made from
when there is one (the generated corpus, and any Word file a PDF came
from), or from a truth file written by hand (read_truth); otherwise only the checks that need no source run, against what
poppler's pdftotext reads from the PDF.

  text        words of the PDF found in the export, and words of the export
              found in the PDF (F1 of the two, as multisets)
  order       those words in the same order (longest common subsequence
              over the shorter of the two)
  paragraphs  source paragraphs that come out as one paragraph each, with
              nothing joined to them or split from them
  headings    source headings exported as headings (a Heading or Title
              style, or an outline level)
  lists       source list items exported as list items (numbering, a List
              style; a typed bullet or number counts half)
  tables      source table cells found in the export's table cells
  fonts       runs that name their font, and the source's fonts among them
  images      pictures in the export against pictures in the source (or
              the PDF's own image objects)

Lines broken by hand inside a paragraph (a Word line break) count as
paragraphs of their own on both sides: either way reads the same.
"""
import collections
import difflib
import json
import re
import subprocess
import sys
import unicodedata
import zipfile

import docx
from docx.oxml.ns import qn
from docx.text.paragraph import Paragraph

MAX_WORDS = 15000  # order is quadratic: long documents are scored on their start


def words(text):
    """Lower-case words with accents and letters of every script kept,
    punctuation dropped, words split over a line by a hyphen joined."""
    text = unicodedata.normalize("NFKC", text)
    text = re.sub(r"(\w)-\s*\n\s*(\w)", r"\1\2", text)
    return re.findall(r"\w+", text.lower())


def norm(text):
    return " ".join(words(text))


def key(text):
    """A paragraph's words without a typed list number in front, so a
    list item matches whether its number is numbering or typed text."""
    return norm(re.sub(r"^\s*(\(?\d{1,2}[.)]|[a-z][.)])\s+", "", text))


def lines_of(paragraph_el):
    """A w:p's text split at its hand-made line breaks."""
    out, cur = [], []
    for el in paragraph_el.iter():
        if el.tag == qn("w:t"):
            cur.append(el.text or "")
        elif el.tag == qn("w:tab"):
            cur.append("\t")
        elif el.tag in (qn("w:br"), qn("w:cr")):
            out.append("".join(cur))
            cur = []
    out.append("".join(cur))
    return [x for x in out if x.strip()]


def is_heading(p):
    name = (p.style.name if p.style is not None else "") or ""
    if name.startswith(("Heading", "Title")):
        return True
    ppr = p._p.pPr
    return ppr is not None and ppr.find(qn("w:outlineLvl")) is not None


def style_chain_has_numbering(style):
    while style is not None:
        ppr = style.element.pPr
        if ppr is not None and ppr.find(qn("w:numPr")) is not None:
            return True
        style = style.base_style
    return False


def list_kind(p):
    """1 for a real list item, 0.5 for a typed bullet or number, else 0."""
    ppr = p._p.pPr
    if (ppr is not None and ppr.find(qn("w:numPr")) is not None) or "List" in ((p.style.name if p.style is not None else "") or ""):
        return 1.0
    if style_chain_has_numbering(p.style):
        return 1.0
    return 0.5 if re.match(r"\s*([•●◦▪‣–\-*]|\(?\d{1,2}[.)]|[a-z][.)])\s", p.text) else 0.0


def read_docx(path):
    """What a Word file holds: body paragraphs (with heading and list
    marks), table cells, fonts named by runs, pictures."""
    d = docx.Document(path)
    paras = []
    # Every paragraph of the body, those in text boxes and content controls
    # too; those in tables are cells.
    body = [Paragraph(el, d) for el in d.element.body.iter(qn("w:p")) if not any(a.tag == qn("w:tbl") for a in el.iterancestors())]
    for p in body:
        h, li = is_heading(p), list_kind(p)
        for line in lines_of(p._p):
            paras.append({"text": line, "heading": h, "list": li})
    cells = []
    for t in d.tables:
        for row in t.rows:
            for c in row.cells:
                if c.text.strip():
                    cells.append(norm(c.text))
        # Text in tables counts towards text and order, not paragraphs.
    runs = named = 0
    fonts = collections.Counter()
    default = ""
    rpr = d.styles.element.find(qn("w:docDefaults"))
    if rpr is not None:
        f = rpr.find(".//" + qn("w:rFonts"))
        if f is not None:
            default = f.get(qn("w:ascii")) or ""
    for r in d.element.body.iter(qn("w:r")):
        t = "".join(x.text or "" for x in r.iter(qn("w:t")))
        if not t.strip():
            continue
        runs += 1
        f = r.find("./" + qn("w:rPr") + "/" + qn("w:rFonts"))
        name = (f.get(qn("w:ascii")) or f.get(qn("w:hAnsi")) or f.get(qn("w:cs")) or "") if f is not None else ""
        if not name:
            # A run naming no font takes the document's default font.
            name = default
        if name:
            named += 1
            fonts[name] += len(t)
    with zipfile.ZipFile(path) as z:
        images = sum(1 for n in z.namelist() if n.startswith("word/media/"))
    text = "\n".join(p["text"] for p in paras) + "\n" + "\n".join(cells)
    return {"paras": paras, "cells": cells, "runs": runs, "named": named, "fonts": fonts, "images": images, "text": text}


def read_pptx(path):
    from pptx import Presentation
    paras, fonts, images = [], collections.Counter(), 0
    for s in Presentation(path).slides:
        for sh in s.shapes:
            if sh.shape_type == 13:
                images += 1
            if not sh.has_text_frame:
                continue
            title = sh == s.shapes.title
            for p in sh.text_frame.paragraphs:
                if p.text.strip():
                    paras.append({"text": p.text, "heading": title, "list": 0.0 if title else 1.0})
    # Slides' theme fonts are not named on runs; the deck's theme is Calibri.
    fonts["Calibri"] = 1
    text = "\n".join(p["text"] for p in paras)
    return {"paras": paras, "cells": [], "fonts": fonts, "images": images, "text": text}


def read_truth(path):
    """A truth file written by hand for a PDF with no source to read:
    paragraphs separated by blank lines, a heading's starting with "# ",
    a list item's with "- "; fonts on a line "fonts: A, B" at the top."""
    paras, fonts = [], collections.Counter()
    with open(path, encoding="utf-8") as f:
        blocks = [b.strip() for b in f.read().split("\n\n") if b.strip()]
    for b in blocks:
        if b.startswith("fonts:"):
            for name in b[6:].split(","):
                fonts[name.strip()] = 1
            continue
        h, li = b.startswith("# "), b.startswith("- ")
        text = b[2:] if h or li else b
        for line in (text.split("\n") if li or h else [" ".join(text.split("\n"))]):
            paras.append({"text": line, "heading": h, "list": 1.0 if li else 0.0})
    return {"paras": paras, "cells": [], "fonts": fonts, "images": None, "text": "\n".join(p["text"] for p in paras)}


def pdf_images(pdf):
    """Image objects drawn on the PDF's pages (each object once)."""
    try:
        out = subprocess.run(["pdfimages", "-list", pdf], capture_output=True, text=True, timeout=120).stdout
    except subprocess.TimeoutExpired:
        return 0
    seen = set()
    for line in out.splitlines()[2:]:
        f = line.split()
        if len(f) > 11 and f[2] == "image" and int(f[3]) > 16 and int(f[4]) > 16:
            seen.add((f[10], f[11]))  # object number, generation
    return len(seen)


def f1(ref, got):
    a, b = collections.Counter(ref), collections.Counter(got)
    both = sum((a & b).values())
    if not ref:
        return None
    r, p = both / len(ref), (both / len(got) if got else 0)
    return 0.0 if r + p == 0 else 2 * r * p / (r + p)


def in_order(ref, got):
    ref, got = ref[:MAX_WORDS], got[:MAX_WORDS]
    if not ref or not got:
        return None
    m = difflib.SequenceMatcher(None, ref, got, autojunk=False)
    return sum(b.size for b in m.get_matching_blocks()) / min(len(ref), len(got))


def main():
    pdf, out = sys.argv[1], sys.argv[2]
    src = sys.argv[3] if len(sys.argv) > 3 else None
    got = read_docx(out)
    truth = None
    if src:
        truth = read_pptx(src) if src.endswith(".pptx") else read_truth(src) if src.endswith(".txt") else read_docx(src)
    ref_text = truth["text"] if truth else subprocess.run(["pdftotext", "-enc", "UTF-8", pdf, "-"], capture_output=True, text=True, timeout=300).stdout
    ref_words, got_words = words(ref_text), words(got["text"])
    s = {"text": None, "order": None, "paragraphs": None, "headings": None, "lists": None, "tables": None, "fonts": None, "images": None}
    if len(ref_words) >= 10:  # fewer: a scan with no text layer, or a picture
        s["text"] = f1(ref_words, got_words)
        s["order"] = in_order(ref_words, got_words)
    have = collections.Counter(key(p["text"]) for p in got["paras"])
    by_text = {}
    for p in got["paras"]:
        by_text.setdefault(key(p["text"]), p)
    if truth:
        tp = [p for p in truth["paras"] if norm(p["text"])]
        if tp:
            left, hit = have.copy(), 0
            for p in tp:
                k = key(p["text"])
                if left[k] > 0:
                    left[k] -= 1
                    hit += 1
            s["paragraphs"] = hit / len(tp)
        hs = [p for p in tp if p["heading"]]
        if hs:
            s["headings"] = sum(1 for p in hs if by_text.get(key(p["text"]), {}).get("heading")) / len(hs)
        ls = [p for p in tp if p["list"] >= 1]
        if ls:
            s["lists"] = sum(by_text.get(key(p["text"]), {}).get("list", 0.0) for p in ls) / len(ls)
        if truth["cells"]:
            gc = collections.Counter(got["cells"])
            s["tables"] = sum((collections.Counter(truth["cells"]) & gc).values()) / len(truth["cells"])
    if got["runs"]:
        named = got["named"] / got["runs"]
        if truth and truth["fonts"]:
            want = {re.sub(r"\W", "", f.lower()) for f in truth["fonts"]}
            have_f = {re.sub(r"\W", "", f.lower()) for f in got["fonts"]}
            found = sum(1 for w in want if any(w in h or h in w for h in have_f if h)) / len(want)
            s["fonts"] = (named + found) / 2
        else:
            s["fonts"] = named
    want_images = truth["images"] if truth and truth["images"] is not None else pdf_images(pdf)
    if want_images:
        s["images"] = min(1.0, got["images"] / want_images)
    vals = [v for v in s.values() if v is not None]
    s = {k: (round(v, 3) if v is not None else None) for k, v in s.items()}
    s["score"] = round(sum(vals) / len(vals), 3) if vals else None
    s["paragraph_count"] = {"export": len([p for p in got["paras"] if norm(p["text"])]), "source": len([p for p in truth["paras"] if norm(p["text"])]) if truth else None}
    print(json.dumps(s))


if __name__ == "__main__":
    main()
