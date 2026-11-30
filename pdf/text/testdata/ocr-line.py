# Makes ocr-line.pdf: a "scan" (a grey picture of a line of type, drawn
# as paths here) under recognised text, invisible (3 Tr), as OCR tools
# write it: the in-place editor's draft must paint the cover saving paints.
import sys, pikepdf
p = pikepdf.new()
font = pikepdf.Dictionary(Type=pikepdf.Name.Font, Subtype=pikepdf.Name.Type1, BaseFont=pikepdf.Name.Helvetica, Encoding=pikepdf.Name.WinAnsiEncoding)
content = b"""
q 0.2 g 72 700 220 12 re f Q
BT 3 Tr /F1 12 Tf 72 702 Td (Internationally recognised words here) Tj ET
BT 3 Tr /F1 12 Tf 72 684 Td (and a second recognised row below it) Tj ET
"""
page = pikepdf.Page(pikepdf.Dictionary(Type=pikepdf.Name.Page, MediaBox=[0, 0, 400, 760],
    Resources=pikepdf.Dictionary(Font=pikepdf.Dictionary(F1=font)), Contents=p.make_stream(content)))
p.pages.append(page)
p.save(sys.argv[1])
