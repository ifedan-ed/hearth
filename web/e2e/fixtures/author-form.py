#!/usr/bin/env python3
# A journal's author declaration, made up from scratch for the signing
# tests (web/e2e/signing-places.spec.ts, internal/pdfops
# detect_author_test.go): a patient consent paragraph with its
# "Signature:" line, a table of 13 authors whose rows read
# "Title and name: ___ Highest degree: ___ Signature: ___ Date: ___"
# (typed underscores, as a word processor's form has them), and the
# corresponding author's declaration with its own "Signature:" line.
#
# Two files: author-form.pdf, flat (only printed lines), and
# author-form-fields.pdf, the same page with a real AcroForm signature
# field over every signature line (15 in all). No library: the PDF is
# written by hand in Helvetica, so the geometry below is exact and
# author-form.json records it for the tests.
#
#   python3 web/e2e/fixtures/author-form.py   (writes beside itself)
import json
import os

W, H = 595, 842
SIZE = 9  # the body's type size

# Helvetica's widths (1/1000 em) for the characters used.
WIDTHS = {' ': 278, ',': 278, '-': 333, '.': 278, ':': 278, '_': 556, 'A': 667, 'C': 722, 'D': 722, 'E': 667,
          'F': 611, 'H': 722, 'I': 278, 'J': 500, 'P': 667, 'R': 722, 'S': 667, 'T': 611, 'W': 944, 'a': 556,
          'b': 556, 'c': 500, 'd': 556, 'e': 556, 'f': 278, 'g': 556, 'h': 556, 'i': 222, 'k': 500, 'l': 222,
          'm': 833, 'n': 556, 'o': 556, 'p': 556, 'q': 556, 'r': 333, 's': 500, 't': 278, 'u': 556, 'v': 500,
          'w': 722, 'x': 500, 'y': 500, 'z': 500}


def width(s, size=SIZE):
    return sum(WIDTHS[c] for c in s) * size / 1000


ops = []      # the page's content stream
lines = {}    # where each line to write on is: name -> [x0, y_top, x1, baseline]


def text(x, y, s, font='F1', size=SIZE):
    """Text at x with its baseline y points from the top of the page."""
    esc = s.replace('\\', '\\\\').replace('(', '\\(').replace(')', '\\)')
    ops.append(f'BT /{font} {size} Tf {x:.2f} {H - y:.2f} Td ({esc}) Tj ET')


def labelled(x, y, label, to, name):
    """A label and typed underscores after it up to x = to; records the
    underscores' run as the place to write."""
    text(x, y, label)
    start = x + width(label)
    n = int((to - start) / width('_'))
    text(start, y, '_' * n)
    lines[name] = [round(start, 2), round(y - 14, 2), round(start + n * width('_'), 2), y]


text(40, 60, 'Author Declaration Form', 'F2', 16)
text(40, 78, 'Journal of Case Reports in Child Health')
text(40, 112, 'Patient consent', 'F2', 11)
text(40, 130, 'I confirm that the patient, or the parent or guardian, has given written consent for the publication')
text(40, 142, 'of this case report and of any images in it. A copy of the consent form is kept on file.')
labelled(40, 170, 'Signature: ', 300, 'consent')
text(40, 208, 'Authors', 'F2', 11)
text(40, 224, 'Each author has seen and approved the final manuscript and signs below.')
ROWS = 13
for r in range(ROWS):
    y = 252 + 22 * r
    # Columns as a word processor's tabs put them: each run of
    # underscores ends a few points before the next label.
    labelled(40, y, 'Title and name: ', 214, f'name{r + 1}')
    labelled(218, y, 'Highest degree: ', 334, f'degree{r + 1}')
    labelled(338, y, 'Signature: ', 476, f'signature{r + 1}')
    labelled(480, y, 'Date: ', 556, f'date{r + 1}')
text(40, 556, 'Corresponding author declaration', 'F2', 11)
text(40, 574, 'I am the corresponding author and sign on behalf of all the authors listed above. The manuscript')
text(40, 586, 'has not been published before and is not under consideration elsewhere.')
labelled(40, 614, 'Signature: ', 300, 'corresponding')
content = '\n'.join(ops).encode('latin-1')


def build(fields):
    """The PDF's bytes; with fields, an AcroForm signature field over each
    signature line."""
    objs = []  # object bodies, numbered from 1

    def add(body):
        objs.append(body)
        return len(objs)

    catalog = add(None)
    pages = add(None)
    page = add(None)
    f1 = add(b'<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>')
    f2 = add(b'<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold /Encoding /WinAnsiEncoding >>')
    stream = add(b'<< /Length %d >>\nstream\n' % len(content) + content + b'\nendstream')
    widgets = []
    if fields:
        names = ['consent'] + [f'signature{r + 1}' for r in range(ROWS)] + ['corresponding']
        titles = {'consent': 'Patient consent signature', 'corresponding': 'Corresponding author signature'}
        for n in names:
            x0, top, x1, base = lines[n]
            # PDF space: from the bottom; the field stands on the line.
            rect = f'[{x0:.2f} {H - base - 2:.2f} {x1:.2f} {H - top:.2f}]'
            t = titles.get(n, f'Author {n[9:]} signature')
            widgets.append(add(f'<< /Type /Annot /Subtype /Widget /FT /Sig /T ({t}) /Rect {rect} /F 4 /P {page} 0 R >>'.encode()))
    annots = (' /Annots [' + ' '.join(f'{w} 0 R' for w in widgets) + ']') if widgets else ''
    form = (f' /AcroForm << /Fields [' + ' '.join(f'{w} 0 R' for w in widgets) + '] >>') if widgets else ''
    objs[catalog - 1] = f'<< /Type /Catalog /Pages {pages} 0 R{form} >>'.encode()
    objs[pages - 1] = f'<< /Type /Pages /Kids [{page} 0 R] /Count 1 >>'.encode()
    objs[page - 1] = (f'<< /Type /Page /Parent {pages} 0 R /MediaBox [0 0 {W} {H}] '
                      f'/Resources << /Font << /F1 {f1} 0 R /F2 {f2} 0 R >> >> /Contents {stream} 0 R{annots} >>').encode()
    out = bytearray(b'%PDF-1.7\n%\xe2\xe3\xcf\xd3\n')
    offsets = []
    for i, body in enumerate(objs, 1):
        offsets.append(len(out))
        out += b'%d 0 obj\n' % i + body + b'\nendobj\n'
    xref = len(out)
    out += b'xref\n0 %d\n0000000000 65535 f \n' % (len(objs) + 1)
    for o in offsets:
        out += b'%010d 00000 n \n' % o
    out += b'trailer\n<< /Size %d /Root %d 0 R >>\nstartxref\n%d\n%%%%EOF\n' % (len(objs) + 1, catalog, xref)
    return bytes(out)


here = os.path.dirname(os.path.abspath(__file__))
with open(os.path.join(here, 'author-form.pdf'), 'wb') as f:
    f.write(build(False))
with open(os.path.join(here, 'author-form-fields.pdf'), 'wb') as f:
    f.write(build(True))
with open(os.path.join(here, 'author-form.json'), 'w') as f:
    json.dump({'page': [W, H], 'rows': ROWS, 'lines': lines}, f, indent=1)
    f.write('\n')
