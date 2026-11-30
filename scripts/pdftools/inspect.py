"""Read a PDF's structure for the fidelity harness, independently of
PdfCraft and PDFium (qpdf through pikepdf).

    python3 -I /opt/inspect.py FILE [PASSWORD]

Prints one JSON object: the file's version, encryption and linearisation,
qpdf --check's verdict, the document information and XMP metadata (as a
digest with the dates and ids a save may rightly change taken out), the
bookmarks, attachments, structure tree, layers, form fields and
signatures, and for every page its rotation, boxes, the digest of each
content stream's raw bytes (to prove an untouched page was not rewritten),
the fonts it uses (name, embedding, subset tag, the digest of the font
program, so a font swapped or re-subset shows) and its annotations.

The harness compares two of these (before and after an operation) in Go
(internal/pdfops/fidelity); this script only reads.
"""

import hashlib
import json
import re
import subprocess
import sys

import pikepdf

SUBSET = re.compile(r"^[A-Z]{6}\+")
# XMP properties a save may legitimately change: dates and the instance id.
XMP_VOLATILE = re.compile(
    rb"<(xmp:ModifyDate|xmp:MetadataDate|xmpMM:InstanceID|pdf:Producer)>.*?</\1>|"
    rb"(xmp:ModifyDate|xmp:MetadataDate|xmpMM:InstanceID|pdf:Producer)=\"[^\"]*\"",
    re.S,
)
MAX_FORM_DEPTH = 8


def sha(data):
    return hashlib.sha256(bytes(data)).hexdigest()


def text(obj):
    """A PDF object as plain text for the report."""
    try:
        if isinstance(obj, pikepdf.String):
            return str(obj)
        if isinstance(obj, pikepdf.Name):
            return str(obj)
        return str(obj)
    except Exception:  # undecodable strings stay comparable as bytes
        return repr(bytes(obj)) if isinstance(obj, pikepdf.String) else repr(obj)


def objgen(obj):
    try:
        return "%d %d" % obj.objgen if obj.is_indirect else ""
    except Exception:
        return ""


def font_entry(name, font):
    """One font: its resource name, base font, type, embedding, subset tag
    and the digest of its program (descendant font for Type0)."""
    base = text(font.get("/BaseFont", ""))
    subtype = text(font.get("/Subtype", ""))
    desc = font.get("/FontDescriptor")
    if subtype == "/Type0":
        kids = font.get("/DescendantFonts")
        if kids is not None and len(kids) > 0:
            desc = kids[0].get("/FontDescriptor")
    program = ""
    embedded = subtype == "/Type3"
    if desc is not None:
        for key in ("/FontFile", "/FontFile2", "/FontFile3"):
            f = desc.get(key)
            if f is not None:
                embedded = True
                # The decoded program: storing a font again with other
                # compression is not a change of font; a different subset
                # or face is.
                try:
                    program = sha(f.read_bytes())
                except Exception:
                    program = "unreadable"
    if subtype == "/Type3":
        procs = font.get("/CharProcs")
        h = hashlib.sha256()
        if procs is not None:
            for k in sorted(procs.keys()):
                h.update(k.encode())
                try:
                    h.update(procs[k].read_bytes())
                except Exception:
                    pass
        program = h.hexdigest()
    return {
        "resource": str(name),
        "base": base.lstrip("/"),
        "subtype": subtype.lstrip("/"),
        "embedded": embedded,
        "subset": bool(SUBSET.match(base.lstrip("/"))),
        "program": program,
        "ref": objgen(font),
    }


def fonts_of(resources, seen, depth=0):
    """Fonts a resource dictionary names, and those of the forms it draws."""
    out = []
    if resources is None or depth > MAX_FORM_DEPTH:
        return out
    fonts = resources.get("/Font")
    if fonts is not None:
        for name, font in fonts.items():
            key = objgen(font) or ("%s@%d" % (name, depth))
            if key in seen:
                continue
            seen.add(key)
            try:
                out.append(font_entry(name, font))
            except Exception as e:  # a broken font is still reported
                out.append({"resource": str(name), "error": str(e)})
    xobjects = resources.get("/XObject")
    if xobjects is not None:
        for _, xo in xobjects.items():
            try:
                if xo.get("/Subtype") == "/Form":
                    key = "form " + objgen(xo)
                    if key in seen:
                        continue
                    seen.add(key)
                    out.extend(fonts_of(xo.get("/Resources"), seen, depth + 1))
            except Exception:
                pass
    return out


def contents(page):
    """The digest and object of each content stream of a page."""
    c = page.obj.get("/Contents")
    if c is None:
        return []
    streams = list(c) if isinstance(c, pikepdf.Array) else [c]
    out = []
    for s in streams:
        try:
            out.append({"ref": objgen(s), "sha": sha(s.read_raw_bytes())})
        except Exception as e:
            out.append({"ref": objgen(s), "sha": "error: " + str(e)})
    return out


def box(page, name):
    b = page.obj.get(name)
    return [float(v) for v in b] if b is not None else None


def annots(page):
    out = []
    for a in page.obj.get("/Annots", []) or []:
        try:
            rect = [round(float(v), 3) for v in a.get("/Rect", [])]
            ap = a.get("/AP")
            ap_sha = ""
            if ap is not None and ap.get("/N") is not None:
                n = ap.get("/N")
                try:
                    ap_sha = sha(n.read_raw_bytes()) if isinstance(n, pikepdf.Stream) else sha(repr(sorted(n.keys())).encode())
                except Exception:
                    ap_sha = "unreadable"
            uri = ""
            action = a.get("/A")
            if action is not None and action.get("/URI") is not None:
                uri = text(action.get("/URI"))
            out.append({
                "subtype": text(a.get("/Subtype", "")).lstrip("/"),
                "rect": rect,
                "ref": objgen(a),
                "field": text(a.get("/T", "")),
                "contents": text(a.get("/Contents", "")),
                "uri": uri,
                "ap": ap_sha,
            })
        except Exception as e:
            out.append({"error": str(e)})
    return out


def outlines(pdf):
    out = []
    try:
        with pdf.open_outline() as o:
            def walk(items, depth):
                for it in items:
                    page = ""
                    try:
                        dest = it.destination
                        if isinstance(dest, pikepdf.Array) and len(dest) > 0:
                            page = str(pikepdf.Page(dest[0]).index + 1)
                    except Exception:
                        pass
                    out.append("%s%s|%s" % ("  " * depth, it.title, page))
                    walk(it.children, depth + 1)
            walk(o.root, 0)
    except Exception as e:
        out.append("error: " + str(e))
    return out


def structure(pdf):
    root = pdf.Root.get("/StructTreeRoot")
    if root is None:
        return {"present": False, "elements": 0}
    count = 0
    stack = [root.get("/K")]
    seen = set()
    while stack and count < 200000:
        k = stack.pop()
        if k is None:
            continue
        if isinstance(k, pikepdf.Array):
            stack.extend(list(k))
        elif isinstance(k, pikepdf.Dictionary):
            key = objgen(k)
            if key and key in seen:
                continue
            seen.add(key)
            if k.get("/S") is not None:
                count += 1
            stack.append(k.get("/K"))
    return {"present": True, "elements": count}


def fields(pdf):
    acro = pdf.Root.get("/AcroForm")
    out, sigs = [], 0
    if acro is None:
        return out, sigs, False
    def walk(f, prefix, depth):
        nonlocal sigs
        if depth > 32:
            return
        name = text(f.get("/T", ""))
        full = prefix + "." + name if prefix and name else (name or prefix)
        kids = f.get("/Kids")
        if f.get("/FT") == "/Sig" and f.get("/V") is not None:
            sigs += 1
        if kids is not None and any(k.get("/T") is not None for k in kids):
            for k in kids:
                walk(k, full, depth + 1)
        else:
            out.append(full)
    for f in acro.get("/Fields", []) or []:
        walk(f, "", 0)
    return sorted(out), sigs, acro.get("/XFA") is not None


def qpdf_check(path, password):
    args = ["qpdf", "--check"]
    if password:
        args.append("--password=" + password)
    args.append(path)
    p = subprocess.run(args, capture_output=True, text=True, timeout=300)
    lines = [l for l in (p.stdout + p.stderr).splitlines() if "WARNING" in l or "ERROR" in l.upper()]
    return {"status": p.returncode, "messages": lines[:20]}


def main():
    path = sys.argv[1]
    password = sys.argv[2] if len(sys.argv) > 2 else ""
    out = {"file": path}
    try:
        with open(path, "rb") as fh:
            out["sha"] = sha(fh.read())
        pdf = pikepdf.open(path, password=password)
    except Exception as e:
        out["error"] = str(e)
        print(json.dumps(out))
        return
    out["version"] = pdf.pdf_version
    out["encrypted"] = pdf.is_encrypted
    out["linearized"] = pdf.is_linearized
    out["check"] = qpdf_check(path, password)
    info = {}
    try:
        for k, v in pdf.docinfo.items():
            if k not in ("/ModDate",):
                info[str(k)] = text(v)
    except Exception:
        pass
    out["info"] = info
    xmp = pdf.Root.get("/Metadata")
    out["xmp"] = sha(XMP_VOLATILE.sub(b"", xmp.read_bytes())) if xmp is not None else ""
    out["outlines"] = outlines(pdf)
    atts = {}
    try:
        for name, f in pdf.attachments.items():
            atts[name] = sha(f.get_file().read_bytes())
    except Exception as e:
        atts["error"] = str(e)
    out["attachments"] = atts
    out["structure"] = structure(pdf)
    ocp = pdf.Root.get("/OCProperties")
    out["layers"] = sorted(text(g.get("/Name", "")) for g in (ocp.get("/OCGs", []) if ocp is not None else []))
    out["fields"], out["signatures"], out["xfa"] = fields(pdf)
    pages = []
    for page in pdf.pages:
        seen = set()
        pages.append({
            "rotate": int(page.obj.get("/Rotate", 0)),
            "mediabox": box(page, "/MediaBox"),
            "cropbox": box(page, "/CropBox"),
            "contents": contents(page),
            "fonts": fonts_of(page.obj.get("/Resources"), seen),
            "annots": annots(page),
        })
    out["pages"] = pages
    print(json.dumps(out))


main()
