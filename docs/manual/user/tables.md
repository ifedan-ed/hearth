# Tables

Tables holds lists of records in a grid, like a spreadsheet where each
column has a kind: tasks, issues, contacts, events, an inventory. You
can:

- filter, sort and group the rows;
- keep views of them;
- import and export them;
- share a table with others.

Your own tables are in the Tables app. A [space](spaces.md)'s lists work
the same way.

![A table with a filter, grouping and the summary row.](../images/tables-grid.png)

## Creating a table

1. Open Tables from the launcher.
2. Click New.
3. Type a name, and under Start from choose Blank, Tasks, Issues,
   Contacts, Events or Links.
4. Click Create.

Tables lists the tables you can reach, the most recently changed first.

## Working in the grid

- Click a cell, or move with the arrow keys. Start typing to edit it.
- Enter, Tab or a click on another cell saves. Escape leaves the cell as
  it was. At the end of a row, Tab leaves the grid.
- A number may be written with a decimal point or a decimal comma: 12.5
  and 12,5 are the same. One comma before three digits sets thousands
  apart (1,234). Brackets mean minus, as in spreadsheets. After a number
  only a currency is read (12 EUR), not other letters (5k).
- A date with slashes is read in the order your browser writes dates:
  05/01/2027 is 1 May in the United States and 5 January in most other
  countries. A part over 12 is always the day. Dates with dots are day
  first, and 2027-01-05 is read the same everywhere. Typed without
  slashes, 05012027 is read as 05/01/2027.
- In a choice cell, type the choice's first letters, then Enter.
- Shift with the arrow keys or the mouse picks a block of cells. Copy it
  to Excel or Google Sheets, or paste from them; a paste past the last
  row adds rows. Delete clears the block, and Ctrl+D fills it down.
  Values that do not fit their column are not pasted, and Hearth says how
  many.
- Ctrl+Z undoes (Cmd on a Mac): changed values, and rows you added.
- Rows you ticked stay ticked when others add, delete or sort rows
  meanwhile.
- New row opens an empty record in the side pane; fill it in and click
  Add. You can also type straight into the empty row at the foot of the
  grid.

The header row and the first column stay in place as you scroll. Even a
table with tens of thousands of rows scrolls straight to any of them.

What others change, and new answers to a form, show by themselves while
the table is open. A cell you are typing in is left alone until you
save it. If someone else changed the same row since you opened it,
Hearth says so instead of writing over their change: reload and make
yours again.

### Opening a row's record

Point at a row and click Open (the arrows at the start of the row; on a
touch screen they are always shown) to open its record in the side
pane, with every column. Changes are saved as you make them, and when
you close it. What others change meanwhile shows in it. History
shows when it was changed before, and by whom.

## Adding columns

Click the plus at the end of the header, or Add column in the table menu,
and choose a kind:

Single line of text, Multiple lines of text, Number, Currency, Yes/No,
Date, Date and time, Choice, Multiple choice, Person, Lookup, Hyperlink,
Email, Phone, Rating or Calculated.

A Calculated column works out its value from other columns with a
formula: columns in brackets, numbers, "texts", + - * / & (joins texts),
= <> < > <= >=, and the functions IF, AND, OR, NOT, ROUND, ABS, MIN, MAX,
LEN, UPPER, LOWER, TODAY, ISBLANK and CONCAT. Examples:

- `[Price] * [Quantity]`
- `IF([Due] < TODAY(), "Late", "On time")`

Dates can be compared, not added to. Arithmetic with a text or a date
leaves the cell empty. A formula's text is at most 10,000 characters.

A Lookup column shows
information from a row in another list of the same space.

A column's kind cannot be changed once it is made. To change it, add a
column of the new kind and delete the old one.

### Changing a column

Drag the edge of a column's header to widen it. A column's own menu has
Sort A to Z, Sort Z to A, Filter by this, Summary, Group by this, Move
left, Move right, Hide, Edit column and Delete column.

## Filtering, sorting and grouping

- Search, above the grid, finds rows by any of their words.
- Filter adds conditions. Choose whether rows must match All of these or
  Any of these. Each filter shows above the grid; its cross removes it.
  A day (2027-01-04) on a column with times takes the whole of that day,
  in UTC. "Is not equal to" keeps the rows without a value.
- Sort orders the rows by one or more columns.
- Group groups the rows by a column, with a count for each group.
- Summary, in a column's menu, adds a figure at the foot of the column:
  how many are filled, the sum, the average, the least or the most.
- Show columns, in the table menu, picks which columns are shown.

Changes apply at once, and the view shows Changed until you keep them.

## Saving views

A view is a saved set of filters, sorts, grouping, summaries and shown
columns. The views are tabs above the grid.

- Save view keeps your changes in the current view.
- Save as a new view keeps them as another tab. Tick Everyone sees it to
  share the view with everyone who can open the table; otherwise it is
  yours alone.
- Undo the view's changes goes back to the view as it was saved.
- Delete view removes the current view.

> Note: Anyone who can read a table can keep views of their own.

## Sharing a table

Click Share. Add people, groups or teams, or everyone, and give each Can
view, Can edit or Can manage.

> Note: Only someone with Can manage can share the table further.

## Importing rows

To make a new table from a file, click Import on the Tables page. To add
rows to an existing table, choose Import rows in its table menu.

1. Pick a CSV, TSV or Excel (.xlsx) file.
2. Hearth shows the first rows, with each column's kind guessed from all
   its values. Change a column's name or kind, or Skip it. When you add
   rows to a table, columns are matched by name. Long numbers, such as
   account or tracking numbers of more than 15 digits, are kept as text.
3. Click Import. The import runs in the background with its progress;
   Cancel import stops it, and nothing it wrote is kept.

Rows that do not fit are left out and listed with the reason. Click
Download rows left out to fix them in a spreadsheet and import them
again.

> Note: Up to 200,000 rows and 500 columns can be imported at once.

## Exporting a table

In the table menu, choose Export to CSV or Export to Excel. The file has
what the grid shows: its filters, sort and columns, whether the view is
saved or not. In the Excel file, numbers stay numbers and dates stay
dates.

## Deleting rows and tables

Select rows (Ctrl or Shift with a click on a computer) and click Delete
in the bar that appears.

Delete table, in the table menu, removes the whole table.

## Using Tables on a phone

Rows are shown as cards. Tap one to open its record as a full screen.
Search and Filter are at the top. Sort, Share and Select (to pick rows
to delete together) are in the table menu, the three dots.
