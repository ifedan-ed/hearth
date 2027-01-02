# Forms

Forms makes surveys, sign-up sheets, quizzes and any other set of
questions people answer on a phone or a computer. Everyone can
answer through a link, or only people signed in to Hearth, or only the
people you choose. Every answer is a row of a table in [Tables](tables.md),
so you filter, sort and export the answers there.

![A form's questions, one of them open for editing.](../images/forms-editor.png)

## Creating a form

Forms shows your forms as cards, each with its own colour, whether it is
a draft, open, scheduled or closed, how many answers it has and when it
last changed.

1. Open Forms from the launcher.
2. Click New.
3. Type a name and click Create.

The form opens on its Questions tab with one question to start from.
Hearth also makes a table of the same name in Tables for its answers.

## Adding and editing questions

Click a question to open it for editing. Changes are saved by themselves
a moment after you stop typing; the form's bar, beside its state, says
Saved. Without a connection it says Not saved: what you typed is kept on
the page and saved when the connection is back. Two people can edit a
form at once: each one's changes are added to the other's. When both
change the same question, the later save stands.

1. Type the question under Question.
2. To change its kind, choose another under Kind.
3. Add help text if the question needs it.
4. Turn on Required if it must be answered.

Add question lists the kinds of question; the one you choose is put at
the end of its section, open for editing. The buttons
at the foot of an open question move it up or down, duplicate it or
remove it. After a question, a section or a rule is removed, Undo is
shown for a few seconds.

The kinds of question:

- Short answer and Paragraph: text. A short answer can have a pattern it
  must match, with the message shown when it does not.
- Number, Email, Phone, Date and Time. A number may have a decimal point
  or a decimal comma: 12.5 and 12,5 are the same. One comma before three
  digits (1,500) is not taken, as it may mean either.
- One choice, Several choices and Dropdown: the choices you list. Press
  Enter in a choice to add the next one, or Backspace in an empty one to
  remove it. A list pasted into a choice becomes one choice a line. A
  rule or an answer key that names a choice follows it when you rename
  it. Several choices can ask for at
  least or at most a number of them. Turn on Offer Other in One choice or
  Several choices to add the choice Other with a line for the person's
  own words.
- Ranking: the items you list, which people put in their own order. On
  the form each item has a button to move it up and one to move it down;
  on a computer the items can also be dragged.
- Linear scale: a whole number from 0 or 1 up to 2 to 10, with a label at
  each end. Rating: one to five stars.
- Choice grid: rows and columns, one choice per row, or several with
  Several per row. The answers to a row stay with it when you add, rename
  or remove other rows.
- File upload: a file of the types you list, up to the size you set
  (50 MB at most). Uploaded files go into the folder Forms > the form's
  name in your Files.

For text and numbers, Fewest and Most (characters, or the number itself)
set what an answer may be.

> Note: Removing a question keeps its answers in the form's table, in a
> column of their own. A question nobody has answered yet takes its
> empty column with it, and so does turning Offer Other off, so adding
> it back makes no second column.

> Note: If a question's column is deleted or its choices are changed in
> Tables, the Questions tab lists it above the form. Answers keep coming
> in without that question's answer until you click Repair, which makes
> the column again.

## Showing questions only for some answers

A question or a section can be shown only when earlier answers say so.

1. Open the question, or go to the section.
2. Click Show this question only if (or Show this section only if).
3. Choose an earlier question, a test and a value, such as "Can you
   come? is Yes".
4. Add more conditions if needed, and choose under Match whether all of
   them or any of them must hold.

A question that is not shown is not asked, and anything typed in it
before is not sent.

## Adding a header picture

A header picture is shown above the form's title, across the form.

1. On the Questions tab, click Add a header picture and choose a picture
   on your device, or click From Files and choose one in your Files.
2. To change it, click Change picture; to take it away, click Remove
   picture.

The picture can be a JPEG, PNG, GIF or WebP file of up to 20 MB. It is
kept in the folder Forms > the form's name in your Files. On a phone the
picture is shown less wide and cropped to fit.

## Making a quiz

1. Open the Settings tab.
2. Under Quiz, turn on This is a quiz.
3. Under Show each person their score, choose Right after sending, After
   I review the answers, or Never.
4. On the Questions tab, open each question that has a right answer and
   fill in its Answer key and Points.

These questions can have an answer key:

- One choice and Dropdown: tick the right choice (or several, if each is
  right).
- Several choices: tick every right choice; an answer is right only with
  exactly those.
- Short answer: type the right answers, one a line. Capitals and extra
  spaces do not count.
- Number: type the right number.

A right answer gets the question's points. A question that a rule did
not show is left out of the score.

After sending, people see their score and which questions they got
right, without the right answers. With After I review the answers, the
page says the score comes later; when you are ready, click Release scores
on the Answers tab, and the same page shows the score from then on.
Hide scores takes them away again.

> Note: A score is worked out each time it is shown. If you correct an
> answer key, every answer is scored again.

## Sections

Add section starts a new page of the form, with a title and a
description. People see one section at a time and go on with Next. Remove
a section with its bin button; its questions move to the section before
it.

## Choosing who can answer

Open the Settings tab. Under Who can answer, choose:

- Anyone with the link: no sign-in needed. Your organisation may not
  allow public links; Hearth then says so when you choose it.
- People signed in to Hearth: every member of your organisation.
- Only people I choose: click Choose people, then Grant access to add
  people or teams.

For signed-in people you can also turn on:

- One answer each.
- People can change their answer: they see their answer again when they
  open the form, or from the link after sending it.

Under When, set the date and time the form opens and closes, and the most
answers it takes.

Settings are saved by themselves, as questions are: the form's bar says
Saving… and then Saved. If a setting cannot be saved (a form that closes
before it opens, say), the bar says Not saved and the reason is shown at
the top of the tab; your change stays there to correct.

Under Link, the form's QR code points to the same address. Click Download
PNG or Download SVG to save it for a poster or a slide.

![A form's settings.](../images/forms-settings.png)

## Opening the form and sharing the link

A new form is a draft: nobody can answer it yet. Click Take answers in
the form's bar, and Stop answers to end. A closing date that has passed is
taken away when you click Take answers. Copy link copies the form's
address; Preview opens the form as people see it.

The link stays the same when you change who can answer.

![A form as people fill it in.](../images/forms-fill.png)

## Reading the answers

The Answers tab sums up the answers: how often each choice was given, the
average, lowest and highest of numbers and scales, and the latest texts.

In the answers' table, the first column, Respondent, holds the name of
the person who answered when the form is for people signed in or people
you choose. It is the name they had then, and it stays if their account
is deleted later: the answer is kept, and Created by in Tables and the
CSV and Excel files show that same name. With Anyone with the link,
Respondent is empty, even for someone who is signed in: those answers
do not say who gave them.

You can work in the answers' table while answers come in. Rows and
values you type there are kept: the summary and a quiz's scores count
them, and saving the form again leaves them as they are. A person who
changes their own answer changes only the questions the form asks, never
a column you added.

- Open in Tables opens the answers' table, where each answer is a row:
  filter, sort, group and edit them there.
- CSV and Excel download every answer.
- Import answers brings in answers from a CSV or Excel file, such as
  answers collected on paper.

For Other, the summary lists the latest words people gave. For a
ranking, it lists the items from the highest average place to the
lowest. For a quiz, Scores shows the average, lowest and highest score
and how many answers got each score, and each question shows how many
got it right.

Each answer also appears under the bell. Turn on Email me each answer in
Settings to get an email as well.

![The summary of a form's answers.](../images/forms-answers.png)

## Importing answers from a file

1. On the Answers tab, click Import answers.
2. Choose a CSV, TSV or Excel (.xlsx) file. Its first rows are shown.
3. For each of the file's columns, choose the question it goes into under
   goes into, or leave it out. Columns named like a question are matched
   to it already.
4. Click Import.

When it is done, the dialog says how many rows were imported and lists
any row that was left out, with why (for example, a choice the question
does not have). Click Download rows left out to fix them and import
them again.

> Note: Imported answers are checked as the answers' table checks its
> rows. Rules of the form itself, such as Required, are not applied to
> them.

## Showing a form in a space

A space's page can show a form, where readers answer it without leaving
the page. See [Spaces](spaces.md). Who may answer is still the form's
own setting: a reader the form is not for reads why in its place.

## Deleting a form

1. Open the Settings tab.
2. Click Delete form, then Delete.

The answers stay in the form's table in Tables. Deleting that table in
Tables deletes the form too.
