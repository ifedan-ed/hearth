# Saved pages

Saved pages shows the web pages in your own ArchiveBox inside Hearth. You
can find a page by its title, address or tag, read it without its menus,
see it as it was the day it was saved, and send new pages to the archive.

It is yours alone: each person connects their own ArchiveBox with their own
key, and nobody else in Hearth sees what is in it.

The pages stay in ArchiveBox. Hearth asks for them as you look at them,
keeps no copy, and never changes or deletes one.

![Saved pages in Files.](../images/saved-pages.png)

## Connecting your ArchiveBox

1. In ArchiveBox, sign in as an administrator and open `/admin/api/`.
2. Beside API Keys, click Add. Choose an administrator as the owner:
   ArchiveBox refuses other accounts' keys.
3. Clear the expiry to make a key that does not end, or set a date.
4. Copy the token, then save.
5. In Hearth, go to Settings > Saved pages. Under Address, enter
   the address you open your ArchiveBox at, starting with `https://`. Your
   administrator may have suggested one; you can type another.
6. Paste the token under API key and click Connect.

Files then has Saved pages in its navigation, for you alone.

![Settings, Saved pages.](../images/saved-pages-settings.png)

> Warning: A key from an ArchiveBox administrator can read everything in
> that ArchiveBox, other people's private pages too. Hearth stores it encrypted, for your account only, and does
> not show it again.

> Note: A key that ArchiveBox hands out for a user name and password ends
> after 30 days. Settings says when yours ends within two weeks, and takes
> a new one.

Test connection shows ArchiveBox's version and how many pages it has, or
what is wrong. Disconnect removes the key from Hearth; delete it in
ArchiveBox too if you no longer need it.

## Finding a page

- In [Files](files.md), click Saved pages in the navigation. The newest
  pages come first.
- Type in Find to search titles, addresses and tags.
- Choose a tag to see only its pages.
- Click Search inside pages to look for the words in the pages' own text.
  This takes longer; Cancel stops it.

Saved pages has its own search only. The search at the top of the screen
and the Copilot do not look in it.

## Reading a page

Click a page to open it. What you can choose depends on what ArchiveBox
kept:

- Text is the page's own words, without menus and advertisements.
  Pictures are left out.
- All text is every word on the page, menus included. A page opens on it
  by itself when Text would leave out most of the page, as it often does
  with forum threads.
- As saved shows the page as it looked, as the page itself, a picture or
  a PDF. Links and scripts in it are off.
- Video or Sound plays what was kept with the page.

Original opens the address the page came from. Archive opens the page in
ArchiveBox.

## Saving words to Notes

1. Open a page and choose Text or All text.
2. Select the words you want.
3. Click Save to Notes.
4. Choose a section, then click Save.

The note holds the words as a quotation, with the page's address and the
day above them.

## Saving a new page

1. In Saved pages, click Save a link.
2. Paste the page's address and click Save.

ArchiveBox saves the page in the background; it is at the top of the list
from the start. An address that is saved already opens instead.

You can also click Save to archive when you
[clip a page to Notes](notes.md#saving-pages-from-the-web).
