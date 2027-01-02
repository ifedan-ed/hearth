# Hearth Notes: the file format (syntax v2)

A Hearth notebook is a folder of Markdown files that any tool can read and
write. This is the format, as Hearth reads and writes it. The cases in
`vectors/` (Markdown in, the editor's document out) are the contract
every reader of the format passes: the server's (internal/notes/doc) and
the phone app's. `corpus/` holds awkward files written for the tests
(other tools' syntax, odd spacing, HTML, every line ending): Hearth must
read them and save them back unchanged.

## Where things are

```
/Notebooks/<notebook>/_notebook.json          the notebook's settings
/Notebooks/<notebook>/_resources/             pictures, ink, sketches, files
/Notebooks/<notebook>/<section>/<page>.md     a page
/Notebooks/<notebook>/<section>/<page>/<subpage>.md
```

- A notebook is a folder in /Notebooks; a section is a folder in a
  notebook; a page is a `.md` file in a section.
- Subpages live in a folder with their page's name, beside the page
  (`Asthma.md` and `Asthma/`), to any depth. A folder with no page of its
  name is a group: its pages are listed at the level of the folder.
- Folders and files whose names start with a dot are ignored, and so is
  `_resources`.

## Front matter

Optional, between `---` lines at the very top (after a byte-order mark, if
the file has one). Hearth owns four keys and writes them in place; every
other line is kept exactly as it was, comments and all.

| Key | Meaning |
| --- | --- |
| `hearth-id` | the page's lasting id. A page without one gets one in Hearth's index (made from its file), written into the file with the page's first real change |
| `created` | when the page was made, RFC 3339; `2026-01-02 15:04:05`, `2026-01-02 15:04` and `2026-01-02` are read too, and a value already there is never rewritten |
| `order` | the page's place among its siblings: a key compared as text (below) |
| `also-in` | other sections that list the page: `["Notebook/Section", ...]`, paths from /Notebooks, in the page owner's notebooks |

Read, never written: `tags` (a list, or one value), `onenote-level` (1 to
3, written by the OneNote importer before subpages existed).

A front matter that is not closed is not front matter: the file is all
Markdown.

A file without front matter never starts with a `---` rule that a later
`---` line would close: Hearth writes that first rule as `***` (the same
rule), whether it wrote the rule or an edit brought it to the top
(corpus/31-rules-dashes.md).

## Order

`order` keys are strings of `0-9A-Za-z`, compared byte by byte (so every
tool sorts as Hearth does), never ending in `0`. Between any two keys
there is another, so a move rewrites one file. Pages without a key sort
after the ones with, by when they were made (`created`, else the file's
time), then by name. Sections and notebooks use the same keys, in
`_notebook.json`.

## The notebook's settings file

`_notebook.json`, JSON:

```json
{
  "color": "#0082c9",
  "order": "V",
  "sections": {
    "Cardiology": { "color": "#e9322d", "order": "1" }
  }
}
```

`color` and `order` are the notebook's (its place among the notebooks);
`sections` holds each section's, by folder name. Keys Hearth does not know
are kept. `"kind": "diary"` makes the notebook a diary: a page file whose
name starts with a date (`2026-12-23.md`, `2026-12-23 Lagos.md`) is the
page of that day. Losing the file loses colours, order and the kind,
nothing else.

## The text

CommonMark with GitHub's tables, task lists, strikethrough and bare links,
plus:

| Thing | Written as | In the editor |
| --- | --- | --- |
| Link to a page | `[[Page]]`, `[[Section/Page]]`, `[[Page\|shown text]]` | a link (`wiki:<target>`) |
| Link to a heading, a block | `[[Page#Heading]]`, `[[Page#^id]]` | a link |
| A page or file shown inside | `![[Page]]`, `![[picture.png\|300]]` | a source chip |
| Block id | ` ^id` at the end of a paragraph; on its own line after a list, quote or table | a source chip |
| Tag | `#tag`, `#area/topic` in the text (not digits alone); `tags:` in front matter | text |
| Callout | `> [!note] Title` and the other types; `[!tip]-` folded | a quote, its marker a source chip |
| Checkbox | `- [ ] text`, `- [x] done` | a to-do |
| Task fields | `[due:: 2026-12-01]`, `(key:: value)` (Dataview) | source chips |
| Picture, ink, sketch | `![alt](../_resources/x.png)`; `*.ink.svg`; `*.excalidraw.png` | picture, ink, sketch blocks; in a heading or a table's cell, which hold no blocks, a source chip |
| File | `[name](../_resources/x.pdf)` alone in a paragraph | an attachment |
| Recording | `![Recording ...](../_resources/x.webm)` | a picture block (its player comes with step N12) |
| Underline, highlight | `<u>…</u>`, `<mark>…</mark>` | marks |
| Comment | `%%…%%`, inline or as lines of their own | a source chip, or a Markdown block |
| Math | `$…$` (pandoc's rule: no space inside the dollars, no digit after the closing one), `$$…$$` | a source chip, or a Markdown block |
| Footnote | `[^1]` and `[^1]: text` | a source chip, and a Markdown block |
| Reference link | `[text][label]`, `[text][]`, `[label]` with `[label]: url` | a source chip; the definition a Markdown block |
| Link with a title | `[text](url "Title")` | a source chip (the editor's links hold no title) |
| Footnote definition inside a list item or quote | `- [^1]: text` | the whole item, list or quote a Markdown block |
| Raw HTML | a block, or a tag in a line | a Markdown block, or a source chip |
| Anything else not modelled | as written | a Markdown block |

Inside a wiki link, `\` escapes the next character (`\#`, `\|`, `\]`),
and `|` starts the shown text. In a table cell the separator is `\|` (a
bare `|` ends the cell), as Obsidian writes it there. A page whose name
holds `[`, `]`, `|` or `#` is linked with those escaped; other tools may
not follow such a link.

Read forever, never written for a new link: `[text](note:<id>)` (Hearth's
form before syntax v2). A block written anew turns it into `[[Page]]`;
`hearth notes migrate` does it for whole notebooks. A link to a page that
is gone stays as it was.

### How Hearth names a page in a link

The shortest target that is unique where the link is: the page's name when
no other page of the notebook has it, else its path from the notebook
(`Section/Page`), and for a page in another notebook the path from
/Notebooks (`Notebook/Section/Page`).

### How a link finds its page

First match wins: the path from the linking page's notebook folder; the
only page of that name in the notebook; the path from /Notebooks; the
only page of that name in the owner's notebooks. Names compare without
regard to case. A link nobody can resolve is "not made yet".

## Tables

A table in the file is GitHub's: a first row of headings, a delimiter
row, then rows of cells, every row as wide as the widest. A cell is one
line of text with its marks; a line break in a cell is `<br>`, a `|` in
it `\|`.

A column's alignment is the delimiter row's colons, GitHub's: `:---`
left, `:---:` centre, `---:` right, `---` none (drawn as left). Every
cell of the column carries it (the cell's `align` attribute, `left`,
`center`, `right` or none), and the editor draws the cells so. A table
written anew writes each column's colons in that form, from the first
row's cells; a table left unchanged keeps its own bytes, however its
delimiter row is spaced (`|:-|-:|` stays as it is until the table is
edited).

An editor's table can hold more than that (tables pasted from other
programs do). It is saved as what the file can say, and reads back so:

| In the editor | In the file |
| --- | --- |
| A first row of plain cells | the heading row |
| Heading cells in other rows | cells |
| Several paragraphs or a heading in a cell | lines of the cell, `<br>` between |
| A list in a cell | a line an item: `• item`, `◦ deeper`, `1. item`, `☐ to-do`, `☑ done` |
| A code block or a Markdown block in a cell | its lines, as text |
| A quote in a cell | its blocks, as lines |
| A table in a cell | a line a row, ` · ` between its cells |
| A cell over several columns | the cell, then empty cells for the columns it covered |
| A row shorter than the widest | empty cells at its end |

(`tableRows` and `cellInline` in internal/notes/doc/render.go; both the
writer and the save's comparison go through them, so such a table is
never refused. Before 2026-12-08 it was: "This change could not be saved
exactly".)

The web editor's table bar (web/src/screens/notes/TableBar.tsx and
tableops.ts) adds rows above and below, columns left and right, and
deletes rows, columns and the table. It leaves the table as the file
holds it: the first row headings, no other row of headings only (a row
added above the headings becomes the headings; deleting the headings
makes the next row the headings), and deleting the only row or column
deletes the table. Its cases, from the Markdown in to the Markdown saved,
are web/src/screens/notes/tableops.cases.json, run by both sides
(tableops.test.ts for the actions, TestTableActions for the save).

The bar's Align left, Align centre and Align right set the caret's
column (or the selected columns) and show the column's alignment
pressed; pressing the pressed one clears it back to none. A row added
takes its columns' alignment, a column added has none, and deleting a
row or column leaves the others' as they were. A pasted table keeps its
alignment: a Markdown table's colons, and HTML cells aligned by `align`
or by `text-align` in their style.

## Pasting

What a paste becomes is decided in one place for every editor, the web's
and the apps': `POST /api/v1/notes/paste` with the clipboard's `html`
(when it has any) and `text` answers `kind` and `blocks`, the page's
blocks to put at the selection (internal/notes/paste). Markdown is read
by the page file's own reader, so a paste is exactly what the same text
would be as a page's file, and always saves. `kind` is empty when there
is nothing to convert: the editor then pastes the clipboard as it always
has.

An editor asks only when the clipboard may hold a table or Markdown
(web/src/screens/notes/paste.ts): its HTML has a `<table`, or its text
has a tab and a line break, a pair of Markdown's marks, a sign that
starts a block at the start of a line, or a bullet sign. It never asks
for its own copies, for Paste as plain text (Shift held) or when the
caret is in a code block or a Markdown block: those are pasted as typed.

The rules, in order:

1. HTML with a table in it is converted whole: the table, and the
   headings, lists and text around it. Pictures are left out (their alt
   text stays).
2. Otherwise, HTML with structure (headings, lists, links, bold...) is
   the editor's to read as before, and `kind` is empty.
3. Otherwise (no HTML, or HTML that only wraps text) the plain text is
   read:
   - Rows of cells with tabs between them are a table. The first line
     is the heading row: two cells or more, none empty; at least one row
     follows. A line's end before a row has its cells is a line break in
     the cell it falls in; lines with no tab after a full row are more
     lines of its last cell; a line with fewer cells is a short row; a
     blank line ends the table. Cells are text as copied, never read as
     Markdown.
   - Lines behind a bullet sign (`• ◦ ▪ ▫ ‣ ⁃ ∙ ● ○ ■ □ ◆ ◇ ➢ ➤ ·` and
     a space) are a list, nested by their indents, or by the sign where
     nothing is indented.
   - The rest is read as Markdown, with one difference from a page's
     file: the end of a line inside a paragraph is a line break, not a
     space (pasted text is seldom wrapped by hand).
4. Text in which that finds nothing (only paragraphs of words; lines
   kept as source, such as a stray tag; lines that are code only because
   they are indented) is not Markdown: `kind` is empty and it is pasted
   as typed.

One paragraph pasted into a line joins the line; other blocks go in as
blocks.

What Markdown becomes (the node and mark names of internal/notes/doc):

| Markdown | Block or mark |
| --- | --- |
| `# H` to `###### H`; `H` over `===` or `---` | `heading` (`level` 1 to 6) |
| A paragraph | `paragraph` |
| `**b**`, `__b__` | mark `bold` |
| `*i*`, `_i_` | mark `italic` |
| `~~s~~` | mark `strike` |
| `` `code` `` | mark `code` |
| `<u>…</u>`, `<mark>…</mark>` | marks `underline`, `highlight` |
| `[text](url)`, `<url>`, a bare `https://…` or `www.…` | mark `link` (`href`) |
| Two spaces or `\` at a line's end, `<br>`, a line's end in a paragraph | `hardBreak` |
| ```` ```lang ```` or `~~~` fences; lines indented by four | `codeBlock` (`language`) |
| `> quote` | `blockquote` |
| `- a`, `* a`, `+ a` | `bulletList` of `listItem` |
| `1. a`, `1) a` | `orderedList` (`start`) of `listItem` |
| Items indented under an item | a list inside the `listItem` |
| `- [ ] a`, `- [x] a` | `taskList` of `taskItem` (`checked`) |
| `![alt](src)` | `image` (`src`, `alt`), a block; in a heading or a cell `markdownInline` |
| A pipe table | `table` of `tableRow`; the first row `tableHeader` cells, the others `tableCell`, each one `paragraph` |
| In a cell: marks, `<br>`, `\|` | marks, `hardBreak`, the character `|` |
| `---`, `***`, `___` | `horizontalRule` |
| `[[Page]]` | mark `link` (`wiki:<target>`) |
| Footnotes, reference links, a link with a title, math, comments, raw HTML | kept as written: `markdownInline` (a source chip) or `markdown` (a Markdown block), as in "The text" above |

The tests: internal/notes/paste (every construct, the fixtures in its
testdata) and web/e2e/notes-paste.spec.ts (the same fixtures through the
editor at desktop, phone and iPhone width).

## Saving keeps what was not changed

Hearth never rewrites a file to its own taste (docs/notes-v2.md, B3):

- A page opened and saved with no edit is not written.
- An edit to one block changes only that block's bytes; inside a list, a
  quote or a list item, only that item, at any depth. A ticked box
  changes by one character.
- A block that is written anew keeps the old one's style where Markdown
  offers a choice: bullet sign, number delimiter, fence, setext heading,
  `*` or `_` emphasis.
- The byte-order mark and the line endings (LF or CRLF) are the file's.
- Everything Hearth does not model (the source chips and Markdown blocks
  above) comes back byte for byte, also when the block beside it is
  edited.

The proofs: `internal/notes/doc` (TestVectors, TestCorpus,
TestWorldIdentity, TestWorldLocality, TestWriterRoundTrip, FuzzRead) and
`internal/notes` (TestNotesP1P2, TestNotesP5, TestReindexEqualsIndex).

## The vectors

`vectors/NAME.md` is a file; `vectors/NAME.json` the document a reader
makes of it (ProseMirror JSON, the node and mark names of
internal/notes/doc). A reader passes when it makes the same document for
every vector (attributes the editor leaves at their defaults aside), and
saves each file back to the same bytes. The server's are written from its
reader with `go test ./internal/notes/doc -run TestVectors -update`;
review the difference before committing it.
