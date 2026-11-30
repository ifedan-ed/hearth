# Generates the made-up originals of the repair corpus (no real content).
import io, sys, struct, zlib, random
from docx import Document
from docx.shared import Inches
from openpyxl import Workbook
from openpyxl.drawing.image import Image as XLImage
from pptx import Presentation
from pptx.util import Inches as PI
out = sys.argv[1]
random.seed(7)
words = "river stone lantern harvest orchard meadow copper violet thunder maple quiet ember silver anchor willow canyon".split()
def sentence(n=12): return " ".join(random.choice(words) for _ in range(n)).capitalize() + "."
def png(w=64, h=48, c=(200, 80, 40)):
    raw = b"".join(b"\x00" + bytes(c) * w for _ in range(h))
    def chunk(t, d): return struct.pack(">I", len(d)) + t + d + struct.pack(">I", zlib.crc32(t + d))
    return b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", w, h, 8, 2, 0, 0, 0)) + chunk(b"IDAT", zlib.compress(raw)) + chunk(b"IEND", b"")
open(out + "/pic.png", "wb").write(png())
d = Document()
d.add_heading("Field notes on the orchard", 1)
for i in range(30):
    d.add_paragraph(f"Paragraph {i+1}. " + sentence(25))
    if i == 8:
        t = d.add_table(rows=4, cols=3)
        for r in range(4):
            for c in range(3):
                t.cell(r, c).text = f"Cell {r+1}-{c+1} {random.choice(words)}"
    if i == 15:
        d.add_picture(out + "/pic.png", width=Inches(1.5))
    if i == 20:
        d.add_paragraph("A point in a list", style="List Bullet")
        d.add_paragraph("Another point in a list", style="List Bullet")
d.save(out + "/source.docx")
wb = Workbook()
ws = wb.active; ws.title = "Harvest"
ws.append(["Month", "Field", "Crates", "Note"])
for i in range(60):
    ws.append([f"Month {i%12+1}", random.choice(words), random.randint(1, 900), sentence(5)])
ws2 = wb.create_sheet("Totals")
ws2.append(["Total crates", "=SUM(Harvest!C2:C61)"])
ws2.append(["Label", "Orchard ledger summary"])
ws2.add_image(XLImage(out + "/pic.png"), "D4")
wb.save(out + "/source.xlsx")
p = Presentation()
for i in range(6):
    s = p.slides.add_slide(p.slide_layouts[1])
    s.shapes.title.text = f"Slide {i+1}: {random.choice(words)} {random.choice(words)}"
    s.placeholders[1].text = sentence(10) + "\n" + sentence(8)
    if i in (2, 4):
        s.shapes.add_picture(out + "/pic.png", PI(6), PI(4.5), PI(1.5))
p.save(out + "/source.pptx")
