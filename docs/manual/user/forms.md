# Forms

Forms makes surveys, sign-up sheets, quizzes without scores and any other
set of questions people answer on a phone or a computer. Everyone can
answer through a link, or only people signed in to Hearth, or only the
people you choose. Every answer is a row of a table in [Tables](tables.md),
so you filter, sort and export the answers there.

![A form's questions, one of them open for editing.](../images/forms-editor.png)

## Creating a form

1. Open Forms from the launcher.
2. Click New.
3. Type a name and click Create.

The form opens on its Questions tab with one question to start from.
Hearth also makes a table of the same name in Tables for its answers.

## Adding and editing questions

Click a question to open it for editing. Changes are saved by themselves
a moment after you stop typing; the line above the form says Saved.

1. Type the question under Question.
2. Choose its kind under Kind.
3. Add help text if the question needs it.
4. Turn on Required if it must be answered.

Add question puts a new question at the end of its section. The buttons
at the foot of an open question move it up or down, duplicate it or
remove it.

The kinds of question:

- Short answer and Paragraph: text. A short answer can have a pattern it
  must match, with the message shown when it does not.
- Number, Email, Phone, Date and Time.
- One choice, Several choices and Dropdown: the choices you list. Press
  Enter in a choice to add the next one. Several choices can ask for at
  least or at most a number of them.
- Linear scale: a whole number from 0 or 1 up to 2 to 10, with a label at
  each end. Rating: one to five stars.
- Choice grid: rows and columns, one choice per row, or several with
  Several per row.
- File upload: a file of the types you list, up to the size you set
  (50 MB at most). Uploaded files go into the folder Forms > the form's
  name in your Files.

For text and numbers, Fewest and Most (characters, or the number itself)
set what an answer may be.

> Note: Removing a question keeps its answers in the form's table, in a
> column of their own.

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

## Sections

Add section starts a new page of the form, with a title and a
description. People see one section at a time and go on with Next. Remove
a section with its bin button; its questions move to the section before
it.

## Choosing who can answer

Open the Settings tab. Under Who can answer, choose:

- Anyone with the link: no sign-in needed. Your organisation may not
  allow public links; Hearth then says so when you save.
- People signed in to Hearth: every member of your organisation.
- Only people I choose: click Choose people, then Grant access to add
  people or teams.

For signed-in people you can also turn on:

- One answer each.
- People can change their answer: they see their answer again when they
  open the form, or from the link after sending it.

Under When, set the date and time the form opens and closes, and the most
answers it takes. Click Save.

![A form's settings.](../images/forms-settings.png)

## Opening the form and sharing the link

A new form is a draft: nobody can answer it yet. Click Open in the form's
bar to take answers, and Close to stop. Copy link copies the form's
address; Preview opens the form as people see it.

The link stays the same when you change who can answer.

![A form as people fill it in.](../images/forms-fill.png)

## Reading the answers

The Answers tab sums up the answers: how often each choice was given, the
average, lowest and highest of numbers and scales, and the latest texts.

- Open in Tables opens the answers' table, where each answer is a row:
  filter, sort, group and edit them there.
- CSV and Excel download every answer.

Each answer also appears under the bell. Turn on Email me each answer in
Settings to get an email as well.

![The summary of a form's answers.](../images/forms-answers.png)

## Deleting a form

1. Open the Settings tab.
2. Click Delete form, then Delete.

The answers stay in the form's table in Tables. Deleting that table in
Tables deletes the form too.
