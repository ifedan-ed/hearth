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

Open the library or collection where you want the reference.
Select Add reference.
The window shows the destination above the three tabs.
Your text stays in place when you switch tabs.
If the connection drops before you get a confirmation, check the
library before trying again. Hearth keeps your draft open.

### Adding papers by identifier

1. Select Identifiers.
2. Paste a DOI, PMID, PMCID, arXiv number or ISBN. Separate several
   identifiers with spaces or line breaks.
3. Select Add or press Ctrl+Enter (Command+Enter on a Mac).

Hearth looks up each reference at its source.
A single new reference opens in the sidebar.
For a list, the result shows how many references were added and
the first five titles. Select a title to open its record.
Select Edit list to correct failed identifiers. Only those entries
return to the form. Select Done to finish without trying them again.

![Adding references by identifier to a collection.](../images/references-add.png)

### Adding a reference by hand

1. Select By hand.
2. Choose the type of work and enter its title.
3. Enter each author on a separate line, with the family name first
   and a comma before the given name.
4. Enter the publication details. Select More details for other
   fields, including the abstract and tags.
5. Select Add.

For a web page, enter the website and its web address. For a book,
enter its series and ISBN. If an identifier matches a verified reference
that is already in the library, Hearth keeps that record and shows
your draft. Select Open existing reference to review the saved details.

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

1. Select Import a file.
2. Under References already in the library, choose Use the library's
   reference or Import as copies to merge. The first option puts an
   existing reference into the open collection. The second keeps both
   copies and lists them in Duplicates.
3. Select Choose a file or drop one file in the window. The import
   starts as soon as you choose the file. The limit is 50 MB.

Hearth shows the number added and the number already in the library.
Select the latter to see the titles and why they matched.
Select a title to open the existing record.
Any problems appear below the totals.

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
3. On a phone, tap Filters to show the search options. You can set
   years, Best match or Most recent, Free full text and publication types.
4. Click Search.

For plain searches with fewer than five papers, Hearth asks PubMed
for spelling suggestions. Click Did you mean to try the suggested words.
Hearth skips the spelling check for field tags such as [ti].

Point at a result's title to read the start of its abstract. Click
Abstract under a result to read all of it; on a phone, tap Abstract.

Save to starts with the library and collection you opened Search PubMed
from if you can add papers there. Check the destination above the
results before adding a paper. In library means the paper
is already in that library. Switch to a team library to add it there
as well. Click Add beside one paper, or tick up to 200 papers and
click Add. A paper that fails to save stays available to try again.

Choose a collection to file papers in it. You can add a paper already
in the library to a collection without making a second copy. When the
paper is saved, its row shows In collection.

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

In a Word document, put the cursor where you want the citation, then
open Citations → Insert citation. On a phone, open Citations
from the editor's menu. The Cite panel opens over the document.

### Find a paper

Choose your library, a shared library or a collection. The first 50
works appear. Show more loads the next page. If the document
already contains citations, In this document opens first. If you
start searching or choose a library while the document loads, the
panel keeps your choice.

Type in the search box. Open Search options to choose the current
collection or all libraries, which fields to search and whether to
include PubMed. Press Enter to search immediately. You can use results
from one source while the other is still loading.

Select a title to see its authors, journal, DOI and PMID links and the
abstract when available. Press Esc or tap outside to close the details.
To keep a PubMed paper, check Save to above the results and select
Save on the paper. You can save several papers to the same collection
without choosing it again. When a paper is saved in more than one
library, choose the library whose link you want to use. If you select
a collection in the paper’s details, you can insert it straight away.
Hearth waits for that save and uses the link in that collection.

### Insert or edit a citation

- Select Insert to cite one work. Inserting a new PubMed paper
  saves it to the selected library first.
- To group several works in one citation, choose Add on each.
  Choose Added to remove a work. Expand Page, prefix, suffix
  to specify a page number or surrounding text. Select Insert 2
  together for two works. The number changes with your selection.
- Wait for Citation inserted before resuming the text. If the editor
  says the citation was saved but could not be formatted, choose
  Citations → Refresh. The field is already in your document.
- To change a citation, put the cursor in it and choose Edit citation.
  You can also select Citation list and choose Edit beside a
  citation. Change the works or pages and select Save. If the
  original reference points to a chapter or section, the panel shows
  that label in place of Page. Alternate links stay with the work.

### Format the document

Style sets the citation style for the whole document. Place the
cursor where the list of works should go and select Bibliography.
It creates one paragraph per work. Refresh updates numbering and
the bibliography after edits or moves. Unlink turns the fields into
plain text. Keep a copy with live fields if you plan to edit them again.

Use DOCX to keep editable citation fields. Citations in ODT files are
saved as plain text. See [Office](office.md) for other editing tools.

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
3. In References, select Import, then Choose a file. Select the .zip
   or choose the .rdf alone to leave out the files.
   Hearth starts importing when you choose the file.

For later imports into the same library, keep Use the library's
reference selected to add only new records.

To take references from Hearth into Zotero:

1. In References, export the library, a collection or a selection as
   Zotero RDF or RIS.
2. In Zotero, choose File > Import and pick the file.

> Note: Notes and tags go with Zotero RDF and RIS. Linked PDFs stay in
> your Hearth files; download them separately if you want them in
> Zotero.
