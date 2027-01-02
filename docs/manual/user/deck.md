# Deck

Deck organises work on boards of cards. The cards are arranged in
stacks, such as "To do", "Doing" and "Done". Everyone a board is shared
with sees changes as they happen.

![A Deck board with three stacks of cards.](../images/deck-board.png)

The navigation lists Upcoming cards and All boards, then your boards.
Archived boards, Shared with you and Deleted boards appear there once
they hold something.

## Creating a board

Select New board, give the board a Title and a colour, and select
Create.

## Managing a board

Open the board's menu (Board actions). It has Edit board (the title and
colour), Duplicate board, Export board, Archive board, Leave board for a
board someone shared with you, and Delete board.

## Restoring a deleted board

Right after you delete a board, select Undo in the notice that follows.
Later, open Deleted boards in the navigation and select Restore next to
the board.

## Sharing a board

1. Open the board and select Board details.
2. Under Sharing, type a name in Share with and pick a person, group or
   team.
3. Set what they may do: Can edit, Can share, Can manage.

Board details also holds the board's Labels (Add label, each with a
title and a colour), its Activity, and the Deleted tab, where stacks and
cards deleted from the board can be restored.

## Adding a stack

Select Add stack at the end of the board and type its title.

Double-click a stack's title to rename it, or use the stack's menu for
Rename stack, Archive all cards and Delete stack. Drag a stack by its
heading to move it.

## Adding a card

Select Add card at the foot of a stack, type the title and press Enter.

## Moving a card

Drag a card within a stack or to another stack. On a touch screen, press
the card for a moment before you drag it.

With the keyboard, press Space on a card (or a stack's heading) to pick
it up, move it with the arrow keys, and press Space again to drop it.

To send a card to a stack on another board, select Move card in the
card's menu. Attachments added by someone who cannot open that board are
left off the card, and Hearth says how many; the files stay in that
person's Files.

## Archiving and deleting cards

The card's menu has Open, Assign to me, Mark as done, Archive card and
Delete card.

Archived cards are hidden. Select Show archived cards above the board to
list them, with Unarchive card.

## Working with a card's details

Open a card to see its details beside the board, or as a page on a
phone.

![A card's details with labels, a due date and a checklist.](../images/deck-card.png)

- Labels: the board's labels.
- Assigned to: select Assign someone and choose people, groups or
  teams.
- Dates: a Start and a Due date and time, with Mark as done. The start
  cannot be after the due date. Overdue cards are shown in red, and the
  people assigned are told when the card falls due.
- Linked cards: other cards this one is linked to. See Linking cards.
- Description: written in Markdown. Lines that start with `- [ ]`
  become a checklist that you tick on the card. The card's tile shows
  how many are done, such as 2/3. If someone else changes the
  description while you are writing, their text is shown above yours:
  select Use theirs, or Keep mine and then Save.
- Attachments holds the files people have put on the card.
- Comments: type in the comment field and select Post. Type @ to
  mention someone; they are told. Comments take Markdown (see
  [Formatting a comment](spaces.md#formatting-a-comment)).
- Activity: what changed on the card and who changed it.

## Attaching a file

1. Open a card and select Attachments.
2. Select Attach from Files.
3. Choose one or more files and select Attach.

To attach a file from your device, select Upload instead. Hearth stores
it in Files under Deck in a folder named after the board.

Everyone who can read the board can read an attachment while the person
who attached it still has access. Changes to the original appear on the
card. If someone moves the file, the attachment follows it. A new file
with the old name stays separate.

If Hearth says the selected file changed, close the picker and choose
the file again. Remove takes an attachment off the card and leaves the
file in Files.

## Giving a card a cover

The first picture attached to a card becomes its cover, shown across
the top of its tile. To change it, open the card and select
Attachments, then select Make cover beside another picture, or Remove
cover.

## Linking cards

1. Open a card and select Link a card under Linked cards.
2. Type words from the other card's title.
3. Select the card.

The link shows on both cards. Select a linked card to open it, or the x
beside it to unlink it. A card on a board you cannot open is counted,
not shown.

## Reading an attachment

Open the card and select Attachments. Select the file name.

If you already have access in Files, the file opens with your usual
permissions. Use the folder button beside the attachment to show it
in Files. If the file opens over the card, press Esc or use Back on
a phone to return to Attachments. If Hearth asks whether to discard
your text changes, select Cancel to keep editing.

If you have access through the board alone, you can read PDFs and
UTF-8 text files (.txt, up to 2 MB) on the card. Use the save button
beside the attachment to keep a separate copy in Files. Download saves
the file to your device, including formats the card cannot show.

For a PDF, use Page zoom to enlarge the page or choose Fit width.
For a longer document, enter the Page number and press Enter.

## Seeing upcoming cards

Upcoming cards lists the cards with a due date across all your boards
that are assigned to you or to nobody, grouped as Overdue, Today, Tomorrow, Next 7 days and Later.

Cards with a due date also show in Calendar in their board's colour,
from their start date when they have one, and on Home. In Tasks, Deck
cards lists the cards due for you; select the circle to mark one done,
or the card to open it in Deck.

## Filtering a board

Select Filter cards above the board and tick what to show: Due
(Overdue, Due in the next 7 days, No due date), Labels, and Assigned to
(Me, the board's people, groups and teams, or Nobody). Select Done.
Choices of one kind show cards matching any of them; different kinds
narrow together. The filters on show under the board's title; select
the x on one to take it off, or Clear filters. Cards cannot be moved
while filters are on.

## Choosing your notifications

Open Board details. Under Sharing, set Notify me about:

- Everything on this board: new cards, comments and due dates on every
  card, besides the below.
- Mentions, assignments and my cards: the default.
- Nothing.

The setting is yours alone and applies to that board.

## Searching cards

Search cards above a board narrows it to the cards that match. Hearth's
search box in the header finds boards and cards across Deck.

## Importing a board

1. Select Import board at the foot of the navigation.
2. Choose the Deck export (JSON) file.
3. Select Import.

Export board writes a board in the same format. Attachments travel
with the board when you can open them in your own Files; on import,
Hearth finds them in your Files and names those it cannot find.
Imported cards are yours, and a comment somebody else wrote is kept with
their name before its text. A team is shared with only when you are in it.
