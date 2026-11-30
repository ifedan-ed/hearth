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
| `created` | when the page was made, RFC 3339 |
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
are kept. Losing the file loses colours and order, nothing else.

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
| Picture, ink, sketch | `![alt](../_resources/x.png)`; `*.ink.svg`; `*.excalidraw.png` | picture, ink, sketch blocks |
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
