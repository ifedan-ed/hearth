"""Generated documents for the PDF-to-Word export's quality checks
(run.sh says how to run them): each made as a Word file with python-docx
(or a slide deck with python-pptx) and printed to PDF by LibreOffice. The
source file stays beside its PDF: score.py reads what a perfect export
holds (paragraphs in order, headings, list items, table cells, fonts,
pictures) from it, so no truth is written by hand. The text is made up.

    python3 -I make_corpus.py OUTDIR

Needs python-docx, python-pptx, Pillow and soffice (LibreOffice) on PATH.
"""
import os
import subprocess
import sys

import docx
from docx.enum.section import WD_SECTION
from docx.enum.text import WD_ALIGN_PARAGRAPH
from docx.oxml.ns import qn
from docx.oxml import OxmlElement
from docx.shared import Inches, Pt

OUT = sys.argv[1]
os.makedirs(OUT, exist_ok=True)

SENTENCES = [
    "The committee reviewed the application and confirmed the award for the coming year.",
    "Funds are released in two parts, the first in January and the second in July.",
    "Each part follows a short report on what was done and what it cost.",
    "Members keep the tools clean and return them to the shed after use.",
    "The club meets on the first Saturday of each month in the community hall.",
    "New members are welcome to join the planting in spring and the harvest in autumn.",
    "Water from the tanks is used before the mains, and the rota is kept on the board.",
    "Questions about the plots go to the office, which answers within a week.",
]


def para(k, n=3):
    return " ".join(SENTENCES[(k + i) % len(SENTENCES)] for i in range(n))


def base(font, size, after=8, line=1.15):
    d = docx.Document()
    st = d.styles["Normal"]
    st.font.name, st.font.size = font, Pt(size)
    st.paragraph_format.space_after, st.paragraph_format.line_spacing = Pt(after), line
    for h in ("Heading 1", "Heading 2"):
        d.styles[h].font.name = font
    return d


def picture(path, w=480, h=200):
    from PIL import Image, ImageDraw
    im = Image.new("RGB", (w, h), (230, 240, 250))
    dr = ImageDraw.Draw(im)
    for k in range(0, w, 40):
        dr.rectangle([k, h // 3, k + 20, h - 10], fill=(60 + k % 150, 120, 180))
    im.save(path)


def letter(name, font, size, after, line, justify=False, link=True):
    d = base(font, size, after, line)
    for s in ["Ref: GR/2026/114", "12 March 2026", "Dear Dr Adeyemi,"]:
        d.add_paragraph(s)
    for k in range(3):
        s = para(k, 3 + k)
        p = d.add_paragraph(s)
        if justify:
            p.alignment = WD_ALIGN_PARAGRAPH.JUSTIFY
    if link:
        p = d.add_paragraph("More about the programme is on our website at ")
        r = p.add_run("https://example.org/grants/.")
        r.font.underline = True
    d.add_paragraph("Yours sincerely,")
    for s in ["Ngozi Okafor", "Director of Programmes", "The Garden Trust"]:
        p = d.add_paragraph(s)
        p.paragraph_format.space_after = Pt(0)
    return name, d


def report(name):
    d = base("Calibri", 11)
    d.add_heading("Annual report of the Garden Trust", 1)
    for k, h in enumerate(["What was done", "What it cost"]):
        d.add_heading(h, 2)
        s = para(k, 4)
        d.add_paragraph(s)
        for item in ["Raised beds rebuilt", "Rain tanks cleaned", "Compost bays turned"][: 2 + k]:
            d.add_paragraph(item, style="List Bullet")
    d.add_heading("Budget", 2)
    rows = [["Item", "Planned", "Spent"], ["Seeds", "1,200", "1,150"], ["Tools", "800", "910"], ["Water", "300", "280"]]
    tab = d.add_table(rows=len(rows), cols=3)
    tab.style = "Table Grid"
    for i, r in enumerate(rows):
        for j, c in enumerate(r):
            tab.cell(i, j).text = c
    for item in ["First, the board approves the plan.", "Second, the office orders the seeds.", "Third, members plant in April."]:
        d.add_paragraph(item, style="List Number")
    img = os.path.join(OUT, name + ".png")
    picture(img)
    d.add_picture(img, width=Inches(5))
    s = para(5, 3)
    d.add_paragraph(s)
    return name, d


def two_columns(name):
    d = base("Times New Roman", 10, 6, 1.0)
    d.add_heading("Shared instruments, idle time", 1)
    sec = d.add_section(WD_SECTION.CONTINUOUS)
    cols = sec._sectPr.xpath("./w:cols")
    c = cols[0] if cols else OxmlElement("w:cols")
    c.set(qn("w:num"), "2")
    c.set(qn("w:space"), "360")
    if not cols:
        sec._sectPr.append(c)
    for k in range(8):
        s = para(k, 4)
        p = d.add_paragraph(s)
        p.alignment = WD_ALIGN_PARAGRAPH.JUSTIFY
    return name, d


def article(name):
    d = base("Times New Roman", 11, 0, 1.0)
    for k in range(6):
        s = para(k, 6)
        p = d.add_paragraph(s)
        p.alignment = WD_ALIGN_PARAGRAPH.JUSTIFY
        p.paragraph_format.first_line_indent = Pt(18)
    return name, d


def slides(name):
    from pptx import Presentation
    pr = Presentation()
    for k, title in enumerate(["Open day plan", "What members do"]):
        s = pr.slides.add_slide(pr.slide_layouts[1])
        s.shapes.title.text = title
        body = s.placeholders[1].text_frame
        for i, item in enumerate(["Beds rebuilt", "Tanks cleaned", "Seeds ordered"][: 2 + k]):
            (body.paragraphs[0] if i == 0 else body.add_paragraph()).text = item
    pr.save(os.path.join(OUT, name + ".pptx"))
    return name, None


MADE = [
    lambda: letter("letter-georgia", "Georgia", 11, 8, 1.15),
    lambda: letter("letter-times-justified", "Times New Roman", 12, 6, 1.0, justify=True),
    lambda: letter("letter-arial-wide", "Arial", 10, 10, 1.5),
    lambda: letter("letter-calibri-nolink", "Calibri", 11, 8, 1.08, link=False),
    lambda: report("report-headings-lists-table"),
    lambda: two_columns("article-two-columns"),
    lambda: article("article-justified-indented"),
    lambda: slides("slides"),
]

for make in MADE:
    name, d = make()
    if d is not None:
        d.save(os.path.join(OUT, name + ".docx"))
src = [f for f in os.listdir(OUT) if f.endswith((".docx", ".pptx"))]
subprocess.run(["soffice", "--headless", "--convert-to", "pdf", "--outdir", OUT] + [os.path.join(OUT, f) for f in src],
               check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=600)
print("\n".join(sorted(f for f in os.listdir(OUT) if f.endswith(".pdf"))))
