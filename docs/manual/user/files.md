# Files

You can keep, open and organise your files in Hearth's web interface.
Files holds your own files and folders, libraries from Spaces, what
other people share with you, and any outside storage you connect.
Earlier versions of each file are kept, and deleted items wait
in the trash before they are gone.

![Files with a folder open and the details pane beside it.](../images/files-folder.png)

## Navigating your files

The navigation on the left has:

- All files: your own files and folders, and shares you have added.
- Recent: what you opened or changed lately. Your notes are not listed
  here; Notes and Home's Notes section show them.
- Favourites: what you starred.
- Shared: what others share with you, what you share, and your links.
  See [Sharing](sharing.md).
- Spaces lists the libraries available to you in Files. If a library
  is missing, open it in [Spaces](spaces.md#working-with-document-libraries).
- Tags: your files by tag.
- Activity: what happened to your files and who did it.
- Library: your books and PDFs for reading, and Highlights: what you
  marked in them. See [Reader and Library](reader.md).
- Saved pages: the web pages in your ArchiveBox, once you have connected
  it. See [Saved pages](saved-pages.md).
- Needs my signature: PDFs others asked you to sign. See
  [Requesting signatures](pdf.md#requesting-signatures).
- At the foot: Trash, how much storage you use, and Files settings
  (your WebDAV address).

Click a folder to open it. The path across the top shows where you are;
click any part of it to go back up.

To type a path, click the empty part of the path bar or the open
folder's name, or press Ctrl+L (Cmd+L on a Mac). The bar shows the whole
path, for example `/Projects/2025/Reports`, selected so you can copy it
or type over it. As you type, the folders that match appear under it
(capitals do not matter); press Tab to take the first one or pick one
with the arrow keys. Press Enter to go there, or Esc to leave the path
as it was. A path that does not exist shows "Not found" and keeps what
you typed. You can also paste a Files address from the browser. This
is on a computer; on a phone the path stays as it is.

The view buttons next to Select show your files as a List or a Grid,
and a folder's pictures as a Timeline; the one in use is highlighted. On
a phone they are in the menu at the top right. List or Grid is kept for every folder;
Timeline is kept only for the folder you chose it in. All your pictures
together are in [Photos](photos.md). Click Name, Size or
Modified above the files to sort by it, and click it again to turn the
order round. Folders stay above files.

## Opening files

Click a file to open it. Pictures, video, audio, text and PDFs open in
Hearth's viewer, Markdown files open formatted, and Word, Excel and
PowerPoint files open in Office when your organisation has it, and as
their words only when it does not. A file Hearth cannot show is offered as a download.

In Shared, select the file name under With you, By you or Links.
If there is no viewer for that file, its details open instead. You
can [open a share](sharing.md#using-what-others-share-with-you) before
adding it to My files.

If Hearth says the file is unavailable or no longer shared with you,
return to Shared and look for the current name. If the file is missing,
ask the owner to check your access.

A web page (an .html file) opens working: its buttons, forms and
animations run. Click Source to see its text, and Page to go back.

> Note: A web page opened in Files runs apart from Hearth. It cannot see
> your files or your account, and it cannot reach the internet, so a
> page that loads pictures or scripts from the web shows without them.

In a folder encrypted end to end, select a PDF to read it on this
device. Page zoom enlarges the page to 125%, 150%, 200% or 300%.
Choose Fit width to see the whole width again. For a document with
more than one page, use Previous page or Next page. To go to a page
directly, type its number in Page number and press Enter. Download saves a
decrypted copy to your device. Print prints from the copy opened on this
device; nothing is sent to the server (see
[Printing a PDF](pdf.md#printing-a-pdf)).

## Opening a file from another app

Select the file name in the other app. A link to a file in Files
opens it with your usual permissions. If you have read access alone,
you can view it without changing the original.

You can read a [Deck attachment](deck.md#reading-an-attachment) or a
[library document](spaces.md#reading-a-document) even when it does
not appear in your Files. Close the reader to return to the card or
library.

## Resizing a picture

1. Open the picture and select Edit.
2. In Resize, enter Width (px) or Height (px), or choose a Preset size.
   With Keep proportions on, the other side follows automatically.
3. Check Before and After, then select Apply.
4. Select Save and choose Save as copy to keep the original file.

See [Resizing a picture](photos.md#resizing-a-picture) for percentages
and fitting a picture into a different shape. Use
[Crop](photos.md#cropping-a-picture) to keep only part of the picture.

## Editing text files

Text files open as text: .txt, .csv, .log, .json, .yaml, .xml and
source code files. Markdown files and Typst documents have their own
editors (see [Editing Markdown files](office.md#editing-markdown-files)).

1. Click the file to open it.
2. Click Edit.
3. Change the text.
4. Click Save, or press Ctrl+S (Cmd+S on a Mac).

A .csv file opens as a table, up to its first 1,000 rows. Select Table to
see its text instead; Edit always edits the text.

Select Wrap lines to fit long lines to the screen. Turn it off to
scroll sideways. In a .txt file, select Fixed width to line up columns
of text. Hearth remembers both settings in this browser. They leave
the file itself unchanged.

The message beside the filename tells you whether your changes have
been saved. Select Read to leave the editor and keep the file open.

![Editing a text file with Wrap lines on.](../images/text-editor.png)

If the file changed while it was opening, select Reload to read the
latest version. If the file moved or was replaced, close the viewer
and find the original again.

Each save keeps the text before it as a version, which you can restore
from the file's details. The file keeps its line endings and encoding.

If you close the file with changes that are not saved, Hearth asks
whether to discard them.

If someone else saved the file while you were editing it, nothing is
overwritten. Choose one of these:

- Keep both: your text is saved as a new file beside the original.
- Replace: your text replaces theirs; theirs is kept as a version.
- Discard mine: their text replaces yours in the editor.

If the file moved or was replaced while you were editing, only Keep
both is available. It saves your draft as a separate file in the
folder you opened, if you can add files there.

> Note: Files shared with you read-only have no Edit. A file locked by
> a program on a computer cannot be saved until the lock is released.
> The plain text viewer opens files up to 10 MB. You can edit UTF-8
> text up to 5 MB.

## Creating folders and files

1. Click New.
2. Choose what to make:
   - Upload files or Upload folder;
   - From a link…;
   - New folder;
   - New text file or New Markdown file;
   - New document, New spreadsheet or New presentation (when Office is
     set up);
   - New PDF, New PDF form or New Typst document.
3. Type a name and confirm.

A new file opens as soon as it is made. When you close it, it is
selected in the list.

> Note: If your organisation requires or suggests end-to-end encryption,
> the New folder dialog has an End-to-end encrypted switch. See
> [Encrypted folders](encrypted-folders.md).

## Uploading files

Click New > Upload files and pick one or more files. Upload folder
uploads a whole folder with everything in it, including empty folders.

The uploads panel at the bottom shows each file or folder as it goes,
with Cancel and Retry. Large files go up in pieces, so an upload that
loses its connection carries on where it stopped.

You can go to another app in Hearth while files upload; Hearth tells you
if one fails. Closing the page while files upload asks first. A file
your computer cannot read is counted in the panel, and the rest go up.

If something with the same name is already there, Hearth asks once for
the whole upload:

- Keep both: the new item gets a free name, such as "Photos (2)".
- Replace: the new file becomes the current one, and the old one is kept
  as a version. For folders this button is Merge.
- Skip: the item is left out.

> Note: Browsers on iPhone and iPad cannot pick folders, so Upload folder
> is not offered there.

### Dragging and dropping

Drag files or folders from your computer onto:

- the folder you have open;
- a folder's row, to upload into that folder;
- All files in the navigation, to upload to the top of your files.

A banner names where the drop will go.

### Uploading from a link

The server can download a file for you, so it never passes through your
device.

1. Click New > From a link….
2. Paste the address into Link.
3. Under Save to, click Change to pick another folder if you need to.
4. Click Download.

The server starts the download at once and it carries on in the
background, even if you close the page. The dialog shows its progress:

- Continue in background closes the dialog; the download goes on.
- Stop download asks first, then cancels the download. Nothing of it is
  kept.

The progress is also in the uploads panel in Files, with its speed, the
time left and its own Stop download, even when you open Files later or
on another device, and a notification tells you when it is done or if
it failed.

A dropped or stalled connection is tried again by itself, and the
download goes on from where it stopped when the other server allows it.
A large file may come over several connections at once. A restart of
Hearth does not lose what was already downloaded.

When the link opens a web page instead of a file, Hearth follows the
page to the file it names, as an article's page names its PDF. A page
that asks you to sign in, or runs a check that you are a person, is
refused with "This link opens a web page, not a file": download the
file in your browser and upload it instead.

Some sites answer people's own networks and no servers. Hearth then says
"The site does not answer this server": download the file in your browser
and upload it.

The file's name comes from the other server, or else from the link. If
the file's contents show another kind than its name says, such as a
picture named .jpg that is a PNG, the extension is corrected.

> Note: Only ordinary web addresses (http and https) on the internet
> work. Your administrator sets the largest size allowed. You can have
> three downloads going at once; when the server is busy with others, a
> download shows Waiting until its turn.

## Moving and copying files

Drag items within Files to move them: drop them on a folder, or on a part
of the path at the top. You can also choose Move or Copy from a row's
menu, or from the bar when several items are selected.

### Choosing a folder

Move and Copy, Save to Files and Save all to Files in Mail, the place
an upload or a link download goes, and the PDF tools' Save in all show
the same folder chooser. Click a folder to open it, or a part of the
path at the top to go back up, then click the dialog's button (Move,
Save here, Choose) to use the folder you have open.

To put the items in a folder that does not exist yet, click New folder.
Type a name and press Enter (or click Create): the folder is made in
the one you have open and opened, so the dialog's button now points at
it. Press Escape, or click the cross, to stop without making one. If the
name is taken, or you may not add folders there, the reason shows under
the name. New folder is not offered in folders you may not add to.

## Selecting several items

On a computer, point at a row and click the circle that appears, or
click its icon. Ctrl-click (Cmd-click on a Mac) adds items one by one,
Shift-click selects a range, and Ctrl+A (Cmd+A) selects everything in
the folder, on every page of it. Escape clears the selection.

On a phone, press and hold a row, then tap more rows. The actions sit in
a bar at the bottom, with Done to finish.

With items selected you can Share (one item), Download, Move, Copy,
Compress, Rename (two or more), Delete or open Details. Several items
download together as one zip (1,000 at most).

## Using the row menu

Right-click a row, or use its menu button, for:

- Open, Open in new tab, Download, Share, Add to favourites, Tags,
  Details, Send to a chat;
- Rename, Move, Copy;
- Compress, and Extract for archives;
- actions other apps add, such as Repair a copy for office files;
- Delete, or Leave share for something shared with you.

Files listed in Recent, Favourites, Tags and Shared, on Home and on the
search page have the same menu, with Open in folder: it opens the folder the
file is in, on the right page, with the file selected. On Home and the
search page, press and hold a file on a phone to open the menu.

## Renaming a file or folder

1. Open the item's menu and choose Rename. On a computer you can
   also focus the row and press F2.
2. Type the new name. In `Budget.Q1.xlsx`, Hearth selects `Budget.Q1`.
   Type `April` to keep the extension and get `April.xlsx`.
3. Press Enter or choose Rename.

To change the extension, select it yourself. For folders, files without
an extension and names that start with a dot, Hearth selects the whole
name.

## Renaming many files at once

1. Select two or more items, then click Rename.
2. Choose Pattern or Find and replace.
   - Pattern: type the new name using `{name}` for the old name and
     `{n}` for a number. Set where the numbers Start and how many Digits
     they have.
   - Find and replace: type what to find and what to replace it with.
     Tick Match case if capitals matter.
3. Check the new names in the list.

Extensions are kept, and nothing is renamed while two names would clash.

## Marking favourites

Click the star on a row, or choose Add to favourites from its menu.
Favourites are listed under Favourites in the navigation and on Home.
Favourites and the files of a tag sort by name, size or date as a folder does.
Click the star again, or choose Remove from favourites, to take one off.

## Working with zip files and other archives

### Compressing files

1. Select the items, then click Compress.
2. Change the name if you want. The zip is made beside the items.
3. Choose Compression: Normal, or None for files that are already
   compressed, such as photos and videos.
4. To protect the zip, type a password under Password (optional). Every
   file inside is encrypted with AES-256.
5. Click Compress.

Compressing runs in the background. The uploads panel shows how far it
is, with Cancel.

> Note: Not every program opens password-protected zips. 7-Zip, WinZip,
> WinRAR, Keka and Windows 11 (version 23H2 and later) do. Older Windows
> and the macOS Archive Utility do not; use 7-Zip or Keka there. Folder
> names inside a zip are never encrypted.

### Extracting an archive

Hearth extracts zip, tar, tar.gz, tar.bz2, tar.xz and RAR files. It
does not read 7z files.

1. Choose Extract from the archive's menu.
2. Under Where, choose to extract into a new folder named after the
   archive, or Extract here to put the items beside it.
3. If the archive is encrypted, type its password.
4. Click Extract.

To take out only some items, open the archive's details and its
Contents section. Select the items you want, then click Extract.

> Note: Items with names that would land outside the folder, and links,
> are listed but never extracted. Your administrator sets limits on how
> much one archive may unpack. Archives cannot be compressed or extracted
> in end-to-end encrypted folders.

## Sending a file to a chat

To talk about a file, put it into a chat in [Talk](talk.md):

1. Select Send to a chat in the file's menu, in the Sharing section of
   its details, or in the bar over an open picture or video. To send
   several files, select them first.
2. Choose the chat.

The file is shared with everyone in the chat, who can view it, and
appears there as a card that opens it. Change or end that access in the
file's Sharing, as for any [share](sharing.md).

An open Office document or PDF has [Send](office.md#sending-the-open-document)
in its own bar.

Send to a chat is there for files you may share. Folders and files in
end-to-end encrypted folders cannot be sent.

## Viewing a file's details

Choose Details from a row's menu, or Folder details for the open
folder. In a viewer, select Details to switch to the pane.

Select Open at the top of the pane to read a supported file. If it
opens over the folder, Close returns to Details. You can also press
Esc or use Back on a phone. Select Close details to leave the pane.

Below the preview and facts are sections that open and close when you
select their names. Sharing is open the first time. After that the
pane opens the sections you left open.

- Sharing: who can reach the item and why, and its links. See
  [Sharing](sharing.md).
- Activity: what happened to it.
- Versions: its earlier versions (files only).
- Comments: notes for the people who share it.
- Tags: your labels for it.

Other apps add their own sections, such as Contents for an archive,
Encryption for a folder, PDF for a PDF or a file that can be converted
to one, and Signatures for a PDF.

> Note: Word, Excel and PowerPoint files have no Comments
> section: their comments are in the editor. See
> [Office](office.md#comments-and-chat).

Each item also has an Internal link. It opens the item in its folder for
anyone who can already reach it; it gives nobody new access.

### Restoring an earlier version

Each time a file is saved, the previous content is kept as a version.
Versions saved close together are thinned out over time, but the last
one before somebody else's change stays. A file keeps a limited number
(your administrator sets how many; 50 by default).

Each version says when it was saved and who replaced it with the next
one.

In the Versions section:

- Restore version makes that version the current one.
- Compare with current shows what changed since that version: the
  lines of a text file, the words added and removed in a document or
  presentation (by slide), the cells of a spreadsheet, or a PDF's pages
  side by side with the changes marked. A very long line of text is
  shown whole, as it was and as it is. A file of more than 500,000
  lines is too large to compare.
- More for this version has Download, and Name version. A version with a
  name is kept when older ones are thinned out.

Restoring saves the old content as a new current version, so the
content it replaces is kept as a version too.

### Adding comments

Type in New comment and click Post. The buttons under the field format
the words you selected; comments take Markdown (see
[Formatting a comment](spaces.md#formatting-a-comment)). You can edit or
delete your own comments. Everyone who can see the file sees its comments.

### Tagging files

Choose Tags in the file's menu. Type a tag in Add a tag and click Add
tag; click the x on a tag to take it off. Click Tags in the navigation
to see every file with a tag.

You see the tags you made and the tags on files you can open. Everyone who
can open a file sees its tags.

## Deleting files

Click Delete. The items move to the trash. Deleting a share only removes
it from your files (Leave share).

A folder of Google Drive can hold documents that Files does not show. If
you delete it in Files they go with it, to the Drive's own trash, and a
message says so. Deleted on a synced computer or through WebDAV, such a
folder stays.

## Restoring a deleted file

Open Trash at the foot of the navigation to see what you deleted.

- Click Restore on a row to put it back where it was.
- Select items, then click Delete for good to remove them now.
- Empty trash removes everything in it.
- A file from an end-to-end encrypted folder is listed as Encrypted file:
  only the folder itself can show its name.

Items in the trash are deleted for good after a time your administrator
sets (30 days by default).

> Note: Your organisation may keep deleted files for longer, or keep
> everything while a legal hold is on your account. Delete for good and
> Empty trash then leave those items in place, with the message "Your
> organisation keeps deleted files for a while: this cannot be deleted
> for good yet" or "Your organisation keeps this: it cannot be deleted
> for good".

## Connecting external storage

You can add folders from other places to your files: S3 or compatible
storage, a Windows share (SMB), SFTP, FTP or FTPS, WebDAV, another
Hearth or compatible server, Google Drive, OneDrive or Dropbox. Your
administrator may also add some for everyone.

1. Go to Settings > External storage.
2. Click Add storage.
3. Choose the Kind, type a Folder name, and fill in the address and
   sign-in details the kind asks for.
4. Click Save. For Google Drive, OneDrive and Dropbox, click Save and
   connect and sign in to that service.

The folder appears at the top of your files. Click Check next to it to
test the connection. Passwords and tokens are stored encrypted.

> Note: External storage is not searched by its contents.

## Accessing your files from other devices

The web interface needs a connection. To keep files on your computer, use
the [desktop sync app](desktop-sync.md). For your phone, see [Phone
apps](phone-apps.md).

Programs that speak WebDAV can also open your files. Click Files
settings at the foot of the navigation to copy your WebDAV address, and
sign in with an [app password](settings.md#app-passwords).
