# Notes

Notes keeps notebooks the way OneNote does: a notebook holds sections,
and a section holds pages. A page can hold typed text, pictures, files,
handwriting and sketches. Several people can write on the same page at
once.

Every page is also an ordinary Markdown file in your Files, under
Notebooks, so the sync apps copy your notes to your computer and any
Markdown editor can open them.

![Notes with notebooks, sections, pages and a page open.](../images/notes.png)

## Creating notebooks, sections and pages

The navigation lists your notebooks under Notebooks, with their sections.
The middle column lists the pages of the section you are in.

1. Click New notebook (the plus beside Notebooks), type a name and click
   Create. A new notebook starts with one section, General.
2. To add another section, open the notebook's menu and click New
   section.
3. Select the section, then click New page above its list of pages.

A notebook's menu also has Rename, Colour, Share, Show in Files and
Delete. A
section's menu has New page, Rename, Colour and Delete.

The arrow beside a notebook folds its sections away, and opens them
again. This browser remembers which notebooks you folded. The notebook
you are in stays open: opening one of its sections unfolds it, and if
you fold it, the section you are in stays in the list.

Your default folder is the section Notes in the notebook Notes. A new
page made with no section of your own open (New page with nothing open,
or with a notebook shared with you read-only) goes there, and Hearth
makes the folder when it is missing. You can move pages out of it and
empty it, but not rename, move or delete it or its notebook. Files, file
managers connected over WebDAV and the sync apps refuse that too, and
so they do for the Notebooks folder that holds them. A page the Copilot
writes for you goes there too, unless you name a notebook.

Pages are saved as you type. Search pages, above the list, finds pages by
their words.

### A diary

A diary is a notebook with one page for each day.

1. Open the navigation in Notes and click Diary. Hearth makes the diary
   and opens today's page.
2. Later, click Diary, then Today, to open the page of the day.

If you do not want a diary, click the cross beside Diary; this browser
does not offer it again. You can still make one: click New notebook and
choose Diary above the name.

The days are listed under their years and months, newest first. The
current month is open and older ones are folded: click a year or a month
to open or fold it. Pages that belong to no day are under Other pages.

The calendar above the list marks the days that have a page with a dot.
Click any day to open its page. A day without a page, yesterday for
example, gets one. The arrows turn to other months.

![A diary: the calendar, and the days under their month](../images/notes-diary.png)

The date at the top of the page is written in the language of your
browser. The day is the one in the time zone of your account in
Settings, or of your browser when none is set.

On disk a day is a file named by its date, for example
Notebooks/Diary/Days/2026-12-23.md, so the days are in order in any file
manager and in the sync apps. A file with such a name that another app
puts there is that day's page. Words may follow the date (2026-12-23
Lagos.md).

> Note: Pages of a diary made before December 2026 have the date written
> out as their name (Monday, December 21, 2026). They stay as they are
> and are listed on their day.

## Writing on a page

Type the title at the top, then the page. The toolbar has Undo and Redo;
Bold, Italic, Underline, Strikethrough and Highlight; headings; Bulleted
list, Numbered list and To-do list; Quote, Code and Table; and:

- Link to a page: a link to another page in your notes. That page then
  shows yours under "Linked from".
- Picture or file: adds a picture or attaches a file. You can also paste
  or drop them onto the page.
- Ink (draw with a pen): a drawing area on the page.
- Sketch: a drawing in Excalidraw, kept on the page as a picture.

### Tables

Table adds a table of three rows and three columns, the first row its
headings. Tab moves to the next cell. While the cursor is in a table, a
second row of buttons shows under the toolbar:

- Add row above and Add row below.
- Delete row. Deleting the first row makes the next one the headings.
- Add column left and Add column right.
- Delete column.
- Align left, Align centre and Align right: the column the cursor is in.
  The column's alignment shows pressed; press it again for none. A new
  row lines up with its columns; a new column starts with none.
- Delete table.

Undo takes back one button press at a time. The page's file keeps the
table as a Markdown table, so other apps that read Markdown show it too.
A picture that another app put in a table's cell or in a heading shows as
its Markdown; it stays in the file as it was.

The usual keys work: Ctrl+B, Ctrl+I, Ctrl+U, Ctrl+Z and Ctrl+Shift+Z (Cmd
on a Mac).

> Note: When your organisation has Dictate, its button in the toolbar
> turns speech into text at the cursor.

### Drawing with a pen

On a tablet with a pen, write on the page: the pen draws at any time,
with its pressure, and its eraser end erases. With a mouse or a finger,
click Draw first; the button shows a tick while Draw is on, and clicking
it again ends drawing.

In Draw, one finger draws and two fingers scroll or zoom the page. A
hand resting on the screen while the pen writes leaves no marks. To draw
with the pen only and scroll with a finger, choose Pen only in the
drawing's More menu; this device remembers it.

The tools while drawing:

- Pen and Highlighter. Click the colour button (or the chosen tool
  again) for five colours and Thin, Medium or Thick. The highlighter lies
  under the pen's lines.
- Eraser: its options button chooses Whole strokes, which takes every
  stroke it touches, or Part, which erases only what is under it.
- Lasso: draw a loop round strokes to select them, drag the selection to
  move it, or click Delete selection.
- Undo and Redo, also Ctrl+Z and Ctrl+Shift+Z. On a narrow screen Redo
  is in the More menu.

While the page is open, each drawing remembers its own Undo and Redo
steps. Draw stays on when the page updates. If someone else draws at
the same time, saving keeps both sets of strokes. Closing the page
ends your Undo history.

A drawing keeps its size beside the text at any window width. The More
menu has Make the drawing taller, which adds room, and Remove the
drawing.

## Organising pages

Each page's menu (Page actions) has:

- Move to section…;
- Also file in…, to list the page in another section as well, without a
  copy; Take out of this section removes it from a section it was filed
  in this way;
- Versions, the page's earlier versions;
- Copy link, for a link straight to the page;
- Full width, so the page fills a wide window;
- Delete.

To rename a page, change its title at the top of the page.

A page's subpages go with it when you rename or move it. Delete removes
only the page: its subpages stay in the section.

### Moving and merging sections

A section's menu in the navigation has:

- Move to notebook…: pick another notebook and click Move. The section
  goes last there, with its pages, their versions and its colour.
- Merge into section…: pick a section, of any of your notebooks, and
  click Merge. The pages go after the ones there, and the empty section
  goes to the trash. A page whose name is taken gets a number behind it.

Links to the pages keep working, from other pages and from outside
Hearth.

The menu lists only notebooks of the same owner, and no diaries. Your
default folder can take another section's pages, but cannot be moved or
merged itself.

If one page cannot be moved, for example because another app has it
locked, nothing is merged and the sections stay as they were.

Pages follow the sharing of where they go. When that changes who sees
them, the dialog says whom they will be shared with and who loses them. A
section you move keeps the shares it has of its own; one you merge away
loses them.

> Note: An end-to-end encrypted section can be moved whole, and stays
> encrypted. It cannot be merged with another, nor can an ordinary section
> go into an encrypted notebook, as Hearth cannot read or seal the pages.

> Note: A merge cannot be undone in one step. To part the pages again,
> select them and use Move to section….

### Tags

A tag marks pages that belong together, whichever notebook they are in.

- To tag a page, type the tag in Add tag under its title and press Enter.
- Or type it in the text: #garden. While you type, Notes offers the tags
  you already have. Press Tab for the first, or choose one.
- To take a tag off a page, click the cross beside it. A tag in the text
  loses its # and the word stays.

A tag has letters, digits, - and _, and cannot be a number alone. Spaces
become -. A / puts one tag under another: a page tagged #garden/party
shows under garden too.

Tags, in the navigation, lists every tag with the number of pages that
have it. Click a tag for its pages, from your own notebooks and from
those shared with you.

![Tags: every tag, and the pages of one](../images/notes-tags.png)

To rename a tag everywhere:

1. Open the tag and click Rename tag.
2. Type the new name and click Rename.

The dialog says how many pages it changes. A name that another tag has
makes the two one tag. Pages you can only read keep the old name.

In a search, tag:garden finds the pages with a tag, and tag:garden plan
those that also hold the word.

To move or delete several pages at once, select them in the list (Ctrl
or Shift with a click, or a long press on a phone) and use the bar that
appears.

## Writing together

Anyone who can edit the page and has it open sees your typing at once,
and you see theirs, with who else is on the page.

## Sharing a notebook

Open the notebook's menu and click Share. Sharing a notebook is sharing
its folder: it appears in the other person's Notes, read only or editable
as you chose. See [Sharing](sharing.md).

When someone shares a notebook with you, the notification opens it in
Notes. The first time, click Add to my notes to keep it there.

### Links to a notebook

A link to a notebook, or to one of its sections, lets people read it.
They cannot edit or upload through it, so the link offers only Can
view. Anyone with the link sees the sections and their pages, with the
page they picked beside the list. On a phone they see the list first,
and the page opens over it with a way back. Each page has its own
address, so you can send a link to one page.

If the notebook is also shared with someone directly and they are
signed in, the link opens it in their own Notes. They can edit it there
if their share lets them. Anyone else who is signed in sees the same
read-only page as everyone else. To let someone add a notebook to their
Notes, share it with them; a link alone does not.

## Saving pages from the web

There are two ways: by a page's address, which works everywhere, and with
the web clipper in a computer's browser.

### Save a web page

1. In Notes, open the navigation and click Save a web page.
2. Paste the page's address, choose the Section and click Save.

Hearth fetches the page and keeps its main text and pictures, with a link
to where it came from. Menus, adverts and forms are left out.

> Note: Hearth sees the page as someone who is not signed in there. For a
> page behind a sign-in, or one that says Hearth found no text on it, open
> it in your browser and use the web clipper.

### The web clipper

Go to Settings > Notes. Under Web clipper:

1. Show the bookmarks bar: press Ctrl+Shift+B (Cmd+Shift+B on a Mac).
2. Drag Clip to Hearth to it.
3. On a web page, click Clip to Hearth in the bar.

If dragging does not work, click Copy the code, make a new bookmark in your
browser and paste the code as its address.

The clipper takes what you selected, or the page's main text when nothing
is selected, with its pictures. A Hearth tab opens: choose the Section and
click Save to Notes.

A browser can hand over only so much at once. A very long page is
shortened: the clipper says that its end is left out, and so does the
note. Save a web page takes such a page whole.

> Note: If the clipper says the browser stopped the new tab, allow pop-ups
> for that page and click it again. A clipper made before December 2026
> goes on working; to have a long page shortened instead of lost, delete
> that bookmark and add it again.

If you have connected an ArchiveBox ([Saved pages](saved-pages.md)), Save
to archive keeps the whole page there as well.

## Importing notes

Click Import notes in the navigation, choose where the notes come From,
and pick the file:

- Joplin (.jex);
- Evernote (.enex);
- OneNote (.onepkg, .one, .zip, .mht): a whole notebook exported from
  OneNote for Windows, a notebook folder downloaded from OneDrive, one
  section, or a page saved as a single web page;
- Markdown notes (.zip), including Joplin's and Obsidian's Markdown
  exports;
- Notes folder in Files.

Each import makes new notebooks; links between the imported notes stay
links. The dialog shows the upload's progress and ends with what was
imported and what was not, under Not imported. A note over 8 MB of
text is left out, and an import that stops part of the way keeps the pages
already made.

Markdown notes keep their front matter: tags, aliases and the keys of
other programs.

From OneNote, sections keep their order and colours, and pages their
order and dates. Text keeps its formatting, lists, to-do boxes, tags and
tables. Pictures and attached files come along, and pen drawings become
ink you can go on drawing on.

> Note: Password-protected OneNote sections cannot be read. Remove the
> password in OneNote first.

## Notes as files

Every page is a Markdown file at Notebooks/notebook/section/page.md in
your Files, with its pictures, drawings and sketches in the notebook's
_resources folder. This means:

- the desktop and phone sync apps keep a copy of your notes;
- versions, trash and sharing work as for any file;
- a page changed outside Notes shows the change the next time you open
  it.
- a page's tags are in the file: in its text, and in the list tags: at its
  top, where Obsidian and other apps read them too;
- a notebook's colours, order and whether it is a diary are in its
  _notebook.json file.

> Note: Notes are not end-to-end encrypted, so search and the
> [Copilot](copilot.md) can read them, with your permissions.
