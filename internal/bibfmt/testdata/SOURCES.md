# Where the test files come from

All are public; none is invented, except the two CSV files, which are
generated for these tests. Fetched 2026-11-24 (the Refer and Web of
Science cases 2026-12-02).

| File | Source | Licence |
| --- | --- | --- |
| zotero/ris.json | Test cases embedded in Zotero's RIS translator, github.com/zotero/translators, RIS.js (lastUpdated 2026-01-05); cases 0-3 and 5-11 (case 4 left out for size) | AGPL-3.0 |
| zotero/bibtex.json | Same, BibTeX.js (2026-08-03), all import cases | AGPL-3.0 |
| zotero/endnotexml.json | Same, Endnote XML.js (2021-07-14), all import cases | AGPL-3.0 |
| zotero/medline.json | Same, MEDLINEnbib.js (2025-04-29), cases 0-3, 5, 8 (the PubMed ones) | AGPL-3.0 |
| zotero/pubmedxml.json | Same, PubMed XML.js (2026-10-07), cases 1, 6, 8 | AGPL-3.0 |
| zotero/csljson.json | Same, CSL JSON.js (2022-09-20) | AGPL-3.0 |
| zotero/refer.json | Same, ReferBibIX.js (2023-10-27), all import cases | AGPL-3.0 |
| zotero/wos.json | Same, Web of Science Tagged.js (2025-08-18), all import cases | AGPL-3.0 |
| zotero-export.csv | Generated for these tests: Zotero's CSV export header (the column names its CSV.js writes, with its byte-order mark), rows made from the public records above (Crossref, PubMed) and Zotero's Refer and Web of Science cases | Generated |
| scopus-export.csv | Generated for these tests: Scopus's CSV export header, rows made from the same public records; author ids, EIDs and links are placeholders | Generated |
| crossref-nejmoa2034577.ris, .bib | Crossref content negotiation for doi.org/10.1056/NEJMoa2034577 (Accept: application/x-research-info-systems, application/x-bibtex) | Crossref metadata, CC0 |
| pubmed-3.nbib | NCBI E-utilities efetch, db=pubmed, id=31194879,23193287,33301246, rettype=medline | NLM public data (PubMed records; abstracts as published) |
| pubmed-23193287.xml | NCBI E-utilities efetch, db=pubmed, id=23193287, retmode=xml | NLM public data |
| biblatex-examples.bib | biblatex package, github.com/plk/biblatex, bibtex/bib/biblatex/biblatex-examples.bib | LPPL 1.3c |
| jabref-endnote-article.xml, jabref-endnote-report.xml | JabRef test resources, jablib/src/test/resources/org/jabref/logic/importer/fileformat/EndnoteXmlImporterTest{Article,Report}.xml | MIT |
| zotero-book-and-snapshot.rdf, zotero-notes.rdf | Zotero test data, github.com/zotero/zotero, test/tests/data/book_and_snapshot.rdf and zotero_rdf.xml | AGPL-3.0 |
| zothero-demo.rdf | github.com/giovannicoppola/zothero, DemoLibrary.rdf (a Zotero RDF export) | MIT |
| scrapbook2zotero.rdf | github.com/burbilog/scrapbook2zotero, samples/standard.rdf (Zotero RDF with nested collections and attachments) | MIT |

The Zotero cases are stored as `{case, input, items}`: the translator's
input and the items Zotero makes of it, attachment entries cut to title,
path, URL and type.
