#!/usr/bin/env python3
"""Builds the field-probe sample documents by hand, in the structure Word
writes when Zotero's Word plugin inserts citations (fieldType "Field"):

  - each citation a complex field: fldChar begin, instrText
    " ADDIN ZOTERO_ITEM CSL_CITATION {json} " split over several runs of at
    most 255 characters (as Word does with long instructions), fldChar
    separate, the formatted result runs, fldChar end;
  - the bibliography a complex field " ADDIN ZOTERO_BIBL {...} CSL_BIBLIOGRAPHY "
    whose result spans several paragraphs;
  - ZOTERO_PREF_1, ZOTERO_PREF_2 custom properties (docProps/custom.xml),
    the document preferences split into 255-character chunks.

All data is generated sample data.

usage: make_samples.py OUT_DIR
"""
import json
import os
import sys
import zipfile
from xml.sax.saxutils import escape

W = 'xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"'
SCHEMA = "https://github.com/citation-style-language/schema/raw/master/csl-citation.json"

PREF = ('<data data-version="3" zotero-version="7.0.11"><session id="Qx7Lp2Vb"/>'
        '<style id="http://www.zotero.org/styles/vancouver" hasBibliography="1" bibliographyStyleHasBeenSet="1"/>'
        '<prefs><pref name="fieldType" value="Field"/><pref name="automaticJournalAbbreviations" value="true"/>'
        '<pref name="delayCitationUpdates" value="false"/><pref name="dontAskDelayCitationUpdates" value="true"/></prefs></data>')

CONTENT_TYPES = """<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/><Override PartName="/word/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/><Override PartName="/docProps/custom.xml" ContentType="application/vnd.openxmlformats-officedocument.custom-properties+xml"/></Types>"""

RELS = """<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/><Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/custom-properties" Target="docProps/custom.xml"/></Relationships>"""

DOC_RELS = """<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/></Relationships>"""

STYLES = f"""<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:styles {W}><w:style w:type="paragraph" w:default="1" w:styleId="Normal"><w:name w:val="Normal"/></w:style><w:style w:type="paragraph" w:customStyle="1" w:styleId="Bibliography"><w:name w:val="Bibliography"/><w:basedOn w:val="Normal"/><w:pPr><w:tabs><w:tab w:val="left" w:pos="384"/></w:tabs><w:ind w:left="384" w:hanging="384"/></w:pPr></w:style></w:styles>"""


def custom_xml(props):
    """props: list of (name, value) strings, written as Word writes them."""
    out = ['<?xml version="1.0" encoding="UTF-8" standalone="yes"?>\n<Properties xmlns="http://schemas.openxmlformats.org/officeDocument/2006/custom-properties" xmlns:vt="http://schemas.openxmlformats.org/officeDocument/2006/docPropsVTypes">']
    for pid, (name, value) in enumerate(props, start=2):
        out.append(f'<property fmtid="{{D5CDD505-2E9C-101B-9397-08002B2CF9AE}}" pid="{pid}" name="{name}"><vt:lpwstr>{escape(value)}</vt:lpwstr></property>')
    out.append('</Properties>')
    return ''.join(out)


def pref_props():
    return [(f"ZOTERO_PREF_{i // 255 + 1}", PREF[i:i + 255]) for i in range(0, len(PREF), 255)]


def item(n, pad=0):
    """A CSL item as Zotero embeds it (itemData), with an optional long
    abstract so the instruction grows to several KB."""
    return {
        "id": 1000 + n,
        "uris": [f"http://zotero.org/users/7654321/items/ITEM{n:04d}"],
        "itemData": {
            "id": 1000 + n, "type": "article-journal",
            "title": f"Sample study number {n} of \"quoted\" outcomes & <markup> in children",
            "container-title": "Journal of Sample Paediatrics", "volume": str(10 + n % 7), "issue": "2",
            "page": f"{100 + n}-{110 + n}", "DOI": f"10.5555/sample.{n}",
            "author": [{"family": "Adeyemi", "given": "T."}, {"family": "Okafor", "given": "N."}],
            "issued": {"date-parts": [[2020 + n % 5, 3]]},
            "abstract": ("Background text with unicode éü– and a backslash \\ . " * pad).strip(),
        },
    }


def citation_json(cid, nums, formatted, plain, pad=0):
    return json.dumps({
        "citationID": cid,
        "properties": {"formattedCitation": formatted, "plainCitation": plain, "noteIndex": 0},
        "citationItems": [item(n, pad) for n in nums],
        "schema": SCHEMA,
    }, ensure_ascii=False, separators=(",", ":"))


def instr_runs(instruction, rpr=""):
    """The instruction split over runs of at most 255 characters, as Word
    writes long field codes."""
    runs = []
    for i in range(0, len(instruction), 255):
        part = escape(instruction[i:i + 255])
        runs.append(f'<w:r>{rpr}<w:instrText xml:space="preserve">{part}</w:instrText></w:r>')
    return ''.join(runs)


def field(instruction, result_runs):
    return ('<w:r><w:fldChar w:fldCharType="begin"/></w:r>' + instr_runs(instruction)
            + '<w:r><w:fldChar w:fldCharType="separate"/></w:r>' + result_runs
            + '<w:r><w:fldChar w:fldCharType="end"/></w:r>')


def t(text, rpr=""):
    return f'<w:r>{rpr}<w:t xml:space="preserve">{escape(text)}</w:t></w:r>'


SUP = '<w:rPr><w:vertAlign w:val="superscript"/></w:rPr>'
ITAL = '<w:rPr><w:i/></w:rPr>'


def cite_super(cid, nums, label, pad=0):
    js = citation_json(cid, nums, "\\super " + label + "\\nosupersub{}", label, pad)
    return field(f" ADDIN ZOTERO_ITEM CSL_CITATION {js} ", t(label, SUP))


def bibliography(entries):
    """A ZOTERO_BIBL field whose result is one paragraph per entry: begin,
    instruction and separate in the first paragraph, end in the last."""
    instr = ' ADDIN ZOTERO_BIBL {"uncited":[],"omitted":[],"custom":[]} CSL_BIBLIOGRAPHY '
    paras = []
    for i, text in enumerate(entries):
        ppr = '<w:pPr><w:pStyle w:val="Bibliography"/></w:pPr>'
        body = t(f"{i + 1}.\t") + t(text)
        if i == 0:
            body = '<w:r><w:fldChar w:fldCharType="begin"/></w:r>' + instr_runs(instr) + '<w:r><w:fldChar w:fldCharType="separate"/></w:r>' + body
        if i == len(entries) - 1:
            body += '<w:r><w:fldChar w:fldCharType="end"/></w:r>'
        paras.append(f'<w:p>{ppr}{body}</w:p>')
    return ''.join(paras)


def document(body_paras):
    return (f'<?xml version="1.0" encoding="UTF-8" standalone="yes"?>\n<w:document {W}><w:body>'
            + ''.join(body_paras)
            + '<w:sectPr><w:pgSz w:w="11906" w:h="16838"/><w:pgMar w:top="1440" w:right="1440" w:bottom="1440" w:left="1440" w:header="708" w:footer="708" w:gutter="0"/></w:sectPr></w:body></w:document>')


def write_docx(path, doc_xml, props):
    with zipfile.ZipFile(path, 'w', zipfile.ZIP_DEFLATED) as z:
        z.writestr('[Content_Types].xml', CONTENT_TYPES)
        z.writestr('_rels/.rels', RELS)
        z.writestr('word/_rels/document.xml.rels', DOC_RELS)
        z.writestr('word/styles.xml', STYLES)
        z.writestr('word/document.xml', doc_xml)
        z.writestr('docProps/custom.xml', custom_xml(props))


def p(inner):
    return f'<w:p>{inner}</w:p>'


def entry(n):
    return f"Adeyemi T, Okafor N. Sample study number {n} of outcomes in children. J Sample Paediatr. {2020 + n % 5};{10 + n % 7}(2):{100 + n}-{110 + n}."


def word_sample():
    """Three citations as Word + Zotero write them, and a bibliography."""
    italic_js = citation_json("Kq2", [2], "(<i>Sample study number 2</i>, 2022)", "(Sample study number 2, 2022)")
    italic = field(f" ADDIN ZOTERO_ITEM CSL_CITATION {italic_js} ",
                   t("(") + t("Sample study number 2", ITAL) + t(", 2022)"))
    paras = [
        p(t("Fever in infants is common.") + cite_super("Ab1", [1], "1") + t(" More text follows.")),
        p(t("An author-date citation with an italic title ") + italic + t(" in the middle.")),
        p(t("A long multi-item citation") + cite_super("Zz9", [3, 4, 5], "3–5", pad=40) + t(" ends here.")),
        p(t("References")),
        bibliography([entry(n) for n in range(1, 6)]),
    ]
    return document(paras)


def many_sample(count):
    paras = [p(t(f"Sentence {i} about outcomes.") + cite_super(f"C{i:04d}", [i], str(i)) + t(" Further words."))
             for i in range(1, count + 1)]
    paras.append(p(t("References")))
    paras.append(bibliography([entry(n) for n in range(1, count + 1)]))
    return document(paras)


def blank_sample():
    return document([p(t("Probe document. Insert here: ")), p(t("Second paragraph.")), p(t("References"))])


ODT_MANIFEST = """<?xml version="1.0" encoding="UTF-8"?>
<manifest:manifest xmlns:manifest="urn:oasis:names:tc:opendocument:xmlns:manifest:1.0" manifest:version="1.2"><manifest:file-entry manifest:full-path="/" manifest:media-type="application/vnd.oasis.opendocument.text"/><manifest:file-entry manifest:full-path="content.xml" manifest:media-type="text/xml"/></manifest:manifest>"""

ODT_CONTENT = """<?xml version="1.0" encoding="UTF-8"?>
<office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0" xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0" office:version="1.2"><office:body><office:text><text:p>Probe document. Insert here: </text:p><text:p>Second paragraph.</text:p></office:text></office:body></office:document-content>"""


def write_odt(path):
    with zipfile.ZipFile(path, 'w', zipfile.ZIP_DEFLATED) as z:
        z.writestr(zipfile.ZipInfo('mimetype'), 'application/vnd.oasis.opendocument.text', compress_type=zipfile.ZIP_STORED)
        z.writestr('META-INF/manifest.xml', ODT_MANIFEST)
        z.writestr('content.xml', ODT_CONTENT)


def main():
    out = sys.argv[1]
    os.makedirs(out, exist_ok=True)
    write_docx(f"{out}/fp-word.docx", word_sample(), pref_props())
    write_docx(f"{out}/fp-blank.docx", blank_sample(), [])
    write_docx(f"{out}/fp-co.docx", blank_sample(), [])
    write_docx(f"{out}/fp-100.docx", many_sample(100), pref_props())
    write_docx(f"{out}/fp-300.docx", many_sample(300), pref_props())
    write_odt(f"{out}/fp-blank.odt")


if __name__ == '__main__':
    main()
