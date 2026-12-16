# References

References is a library of the papers, books and web pages you cite. It
keeps each reference with its authors, journal, identifiers, abstract,
tags and notes, links the PDF from your files, and gives the citations
for documents in Office and Typst. You have your own library, and each
of your teams has one that its members share.

![A library with its collections, open on one collection.](../images/references-library.png)

## Organising references in collections

Collections are the folders of a library, as in Zotero. A reference can
be in several collections at once, and removing it from one leaves it in
the library.

To make a collection:

1. In the navigation, click the plus beside Collections.
2. Type a name and click Create.

To make one inside another, open the collection's menu (the three dots)
and choose New collection inside. A collection with collections inside
it has an arrow before its name; click the arrow to open or close it.
Hearth remembers which ones you left open.

- Show items from subcollections: in a collection, click View and choose
  it to see the references of the collections inside it as well. The
  choice is kept for every collection.
- Unfiled lists the references that are in no collection.
- To move a collection, choose Move to in its menu and pick where it
  goes, or Top level. On a computer you can also drag it onto another
  collection, or onto Collections to move it to the top.
- To put references into a collection, select them and click Add to
  collection. On a computer you can drag them onto the collection in the
  navigation.
- Delete collection removes the collection and those inside it. Their
  references stay in the library.

The Copilot can use your collections as well: see Copilot, "Your
References and its collections".

## Adding references

Click Add reference. The dialog has three tabs:

- Identifiers: paste PMIDs, PMCIDs, DOIs, arXiv numbers and ISBNs, one
  per line or separated by spaces. Hearth looks each up at its source:
  PubMed, Crossref or DataCite, arXiv, Open Library.
- Import a file: choose or drop a file exported from another reference
  manager or database.
- By hand: fill in the fields yourself.

References added while a collection is open go into that collection.

### Importing a file

Hearth reads these formats:

- RIS (.ris), from most databases and reference managers;
- BibTeX and BibLaTeX (.bib);
- CSL JSON (.json);
- Zotero RDF (.rdf), with its collections, or a .zip of a Zotero export
  with its files;
- EndNote XML (.xml), and the Refer files journals offer as an EndNote
  download (.enw);
- PubMed XML, and MEDLINE files saved from PubMed (.nbib);
- Web of Science tagged files (.ciw, savedrecs.txt);
- CSV exported by Zotero or Scopus (.csv).

A PDF in a Zotero .zip is saved to the References folder in your files
and linked to its reference.

Before you import, choose what happens to references that are already
in the library under References already in the library:

- Use the library's reference: the reference is not added again. If you
  are importing into a collection, the reference already in the library
  is put into that collection.
- Import as copies to merge: every reference is added, and the copies
  are listed in Duplicates for you to merge.

When the import ends, Hearth says how many references were added and how
many were already in the library. Click that line to see each one, why it
matched (the same DOI, PMID, ISBN, or title, year and author) and a link
to the reference in your library. References that could not be read are
listed under not added.

A DOI, PMID or ISBN counts as a match only when the titles agree too. A
reference whose DOI or PMID is another paper's in your library (a wrong
identifier in the file) is added as a reference of its own and named in
the list, so the other paper is never put in its place.

### Checked at the source

Every reference you add with an identifier is checked where that
identifier is registered: a DOI at Crossref or DataCite (theses, data
sets and many reports are at DataCite), a PMID at PubMed, an arXiv
number at arXiv, a book's ISBN at Open Library. This happens for
imported files, pasted identifiers, papers added from PubMed or by the
Copilot, and references added by hand.

- When the source's title agrees with the reference's, the source's
  details are kept, and fields the source does not have, such as an
  abstract from your file, stay. The identifier is then the paper's: if
  the paper is already in the library it is not added again but put into
  the collection.
- When the titles disagree, the identifier belongs to another paper. The
  reference is added as it came, as a reference of its own, and the
  import's problems say "identifier doesn't match title" with the paper
  the identifier names.
- A reference without an identifier (a thesis, a report, a book chapter)
  matches one already in the library by its title, year and first
  author, even with a small difference in spelling. Where the server is
  set up for it, Hearth also looks the title up at OpenAlex and adds the
  DOI when exactly one paper there has that title, year and first author.
- When a source cannot be reached, the reference is added as it came and
  checked again later. The import says how many are still to be checked.

The reference's Info shows how it was checked, under Checked. References
that were in your library before these checks are checked once in the
background. Their details are not changed; a DOI found for one and an
identifier that does not match its title show in Info, and copies found
this way appear in Duplicates for you to merge. Nothing is merged or
deleted for you.

## Searching PubMed

1. Click Search PubMed.
2. Type your search. PubMed's own search terms work, such as [au] for an
   author or [ti] for a title.
3. Optionally set years, Best match or Most recent, Free full text, and
   publication types.
4. Click Search.

If a search finds nothing or only a few papers and PubMed knows a better
spelling of your words, Hearth shows Did you mean with that spelling.
Click it to search again with it.

Point at a result's title to read the start of its abstract. Click
Abstract under a result to read all of it; on a phone, tap Abstract.

Papers already in one of your libraries are marked In library. To add
papers, click Add beside one, or tick several and click Add. If you have
more than one library, choose the library first; choose a collection to
put them in it as well. A paper that is already in the library is put
into the collection.

## Finding references

Type in the search box above the list. The search covers titles,
authors, journals, abstracts, tags, notes, DOIs and PMIDs.

While you search, Search in sets what is searched:

- This collection: the collection you are in (with the collections
  inside it when Show items from subcollections is on);
- All references: the whole library;
- Choose collections: tick the collections to search. Ticking a
  collection includes the collections inside it.

## Merging duplicates

Duplicates lists the references that are the same paper:

- the same DOI or PMID;
- the same ISBN, for books;
- the same title, year and first author. Two references with different
  DOIs or PMIDs are never grouped by title. Where one of them has no
  identifier, a title or author's name spelt a little differently still
  counts.

A DOI or PMID that its source says belongs to another paper is not used
to group references.

Below them, Similar: check lists references that may be the same paper:
the same title and first author a year apart (a paper published online
before print), or the same title and year where one copy has no authors.

![Duplicates, with a group of two references.](../images/references-duplicates.png)

To look in one collection only, choose it in the list at the top. Only
the groups with two references in that collection, or in the
collections inside it, are shown.

To merge a group:

1. Click Merge.
2. Under Keep, choose the reference that stays. Hearth suggests the most
   complete one.
3. For each field where the references differ, choose the value to
   keep. Hearth picks the best one first: the full author list with full
   names, the fullest date, the longest abstract and the full journal
   name.
4. Click Merge.

![Merging two references: a choice for each field that differs.](../images/references-merge.png)

Fields only the other references have are added, and the dialog names
them. Tags, collections, notes and linked files of every reference are
kept on the merged one. The other references go to the trash as they
were, so you can restore them. Citations of them in your documents still
find the merged reference, even after the trash is emptied.

If the references in a group are different papers, click Not
duplicates. They are not grouped again. Click Undo in the message to
take it back.

## Exporting references

Click Export in the navigation for the whole library, Export in a
collection's menu for that collection and those inside it, or Export in
the selection bar for the selected references. Choose RIS, BibTeX,
BibLaTeX, CSL JSON, EndNote XML or Zotero RDF.

## Citing in documents

In a Word document in Office, the Citations tab inserts citations from
your libraries and PubMed, and adds the bibliography; see
[Office](office.md). Insert citation shows your libraries, your teams'
and their collections: pick a collection to see its references.

- The search box says what it searches: the collection you picked
  ("Search Handheld echo SR") or all libraries. The button beside it
  chooses where to search, which fields (Title, Creator, Year, or All
  Fields) and whether PubMed is searched too. Results from your
  libraries come first, then PubMed's.
- Click a reference's title, or ⓘ, to see its details: the whole title,
  every author, the journal, the DOI and PMID as links, and the
  abstract. From there you can insert it, add it to a citation of
  several works, or save it to a collection. Press Esc or click outside
  to close it.
- Save keeps a PubMed paper in the place chosen under PubMed (at first,
  the collection you are in, or My library).
- To cite several works in one place, select + on each, then Insert
  together. They become one citation mark, numbered as the style says
  ([2–4] in a numeric style). Each work can have a page, a prefix or a
  suffix.
- Citation list shows the document's citations. Edit beside one opens
  it to add or take out works. Unlink turns the citations into plain
  text.
- Bibliography adds the list of cited works in a paragraph of its own,
  one paragraph per work. Refresh brings the citations and the
  bibliography up to date after you change references or move text.
- Style sets the citation style for the whole document.
- On a phone, open Citations from the editor's menu (the settings
  button). The panel opens over the document.

In a Typst document, use Cite.

## Using References with Zotero

Hearth's References and Zotero are separate libraries; nothing is kept
in step between them. You can use either, or both.

Citations in Word documents are stored the way Zotero stores them,
whichever you insert them with. A co-author who uses Zotero in Word or
LibreOffice can refresh and edit citations you inserted in Hearth, and
you can refresh a document written with Zotero in Hearth.

Which to use:

- Use References when you write in Hearth Office or Typst, share a
  library with your team in Hearth, or work from a browser or a phone.
- Use Zotero's add-in in Hearth Office (the Zotero tab) when your
  library is in Zotero and you want to keep it there. Add your Zotero
  API key in Settings > Office first.
- A document can have citations from both.

To bring a Zotero library into Hearth:

1. In Zotero, right-click the library or a collection and choose Export
   Library or Export Collection.
2. Choose Zotero RDF and tick Export Files to keep the PDFs and the
   collections. Zotero saves a folder; compress it into a .zip.
3. In References, click Import and choose the .zip (or the .rdf alone,
   without files).

Exporting again later and importing into the same library adds only what
is new: references already there are listed and left as they are.

To take references from Hearth into Zotero:

1. In References, export the library, a collection or a selection as
   Zotero RDF or RIS.
2. In Zotero, choose File > Import and pick the file.

> Note: Notes and tags go with Zotero RDF and RIS. Linked PDFs stay in
> your Hearth files; download them separately if you want them in
> Zotero.
