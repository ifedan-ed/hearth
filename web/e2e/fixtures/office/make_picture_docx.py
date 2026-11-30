# Makes picture.docx for office-ai.spec.ts (the Photo Editor test): one
# line of text and the sample picture sunset.png (already in the
# fixtures). Run from this folder: python3 -I make_picture_docx.py
import docx
from docx.shared import Cm

d = docx.Document()
d.add_paragraph('A picture to edit.')
d.add_picture('../sunset.png', width=Cm(8))
d.core_properties.author = 'Hearth tests'
d.save('picture.docx')
