# Photos

Files has a Timeline view: the pictures and videos of a folder and its
subfolders, newest first, by the day each was taken. At the top of
Files it shows all of them. Photos are ordinary files: the timeline reads
them where they are and never copies or moves them.

If you connect your own Immich, its photos can also be picked in Talk,
Mail, Notes and Spaces, and pictures in Files can be sent to it (see
[Immich](#immich)).

## The Timeline view

1. Open a folder in Files, or stay at the top for all of Files.
2. Select Timeline at the top right, beside List and Grid. On a phone
   it is in the menu at the top right.

Files remembers Timeline for that folder only, on that device, also
after the folder is renamed or moved: other folders, and Files itself,
keep showing your list or grid, and so does a new folder given its old
name. Photos' old address shows the
timeline of all of Files for that visit. Each picture is placed by the date
and time it was taken, in the time zone where it was taken.

Scroll to move through time, or drag the scrubber of years and months
down the side to jump. Blurred previews show first and sharpen as the
pictures load.

Some photos carry a mark:

- LIVE: a Live Photo, the still picture and its short video together.
- RAW: a RAW file and the JPEG beside it, shown as one photo.

Each such pair is deleted and restored together.

A new picture shows at the date it was taken as soon as it is uploaded,
whether from the browser, the desktop or phone app, or WebDAV.

## What a folder's timeline holds

A folder's timeline holds everything you see in the folder: its
subfolders, and folders shared with you or spaces' libraries that you
placed inside it. If a share is taken back, its photos leave your
timeline.

External storage and network drives are left out, because they can be
slow and very large. To include one:

1. Open the menu at the top left of the timeline (it shows All).
2. Select the storage's name. A tick shows it is included.

Select it again to leave it out. If an included storage does not answer,
the timeline still opens with what was read before, and a short note at
the top names the storage.

> Note: End-to-end encrypted folders are never shown.

## Viewing a photo or a video

Select a photo to open it.

- Swipe, or use the arrow keys, for the next and previous photo.
- Pinch or double-click to zoom, and drag to move around. The full
  picture loads when you zoom in.
- Videos play in place. On a Live Photo, press and hold LIVE to play it.
- Details shows the date and time with its zone, the file and its
  folder, the size, and the camera, lens and exposure.

## Editing a picture

1. Open the picture and select Edit.
2. Crop, turn and straighten it under Crop, and change light and colour
   under Adjust or Filters. For an exact size, enter Width and Height
   in pixels under Crop (for example 600 × 800) and select Apply size.
   Move the frame or drag a corner to choose what fits. The saved picture
   keeps the size you entered. Choosing another ratio clears that size.
3. Select Save, then choose:
   - Replace: the picture is changed, and the one before is kept as a
     version of the file. Undo, in the message that follows, puts it
     back; so does Versions in the file's details later.
   - Save as copy: a new file is made beside it, and the picture stays
     as it was.

## Selecting several photos

Select a photo's round mark to start selecting, select Select at the
top right of the timeline, or press and hold a photo on a phone, then
select more. The check next to a day's heading
selects the whole day, and holding Shift selects a range.

The bar that appears has Add to favourites, Archive, Hide, Download,
Send to Immich (when Immich is connected) and Delete. Delete moves the
files to the trash in Files.

## Archiving and hiding photos

Archive takes a photo out of the timeline, and Hide moves it to Hidden.
Both are only yours: the file stays where it is, unchanged, and others
who see the folder are not affected.

- In the viewer, open More and select Archive or Hide.
- With photos selected, select Archive or Hide in the bar.

Each shows a message with Undo, which puts the photos back.

To see them, open the menu at the top left of the timeline and select
Archived or Hidden. There, select photos and choose Unarchive or Unhide.
Select All in the same menu to go back to the timeline.

> Note: Hidden asks you to confirm it is you if you have not done so
> recently: select Use a passkey, or enter your password.

## Immich

### Connecting your Immich

1. In Immich, open Account settings, API keys, and make a new key. Give
   it at least user.read, asset.read, asset.view, asset.download and
   album.read. Add asset.upload to send pictures to Immich, asset.update
   to mark favourites, and asset.delete to delete photos (to Immich's
   trash).
2. In Hearth, open Settings, Immich.
3. Check the Address (your administrator may have filled it in), paste
   the key into API key, and select Connect.

Disconnect, on the same page, forgets the key.

> Note: Nothing from Immich is copied into Hearth. Each list is read from
> your Immich when you open it, with your key.

### Adding photos from Immich

From Immich appears where you add pictures once Immich is connected:

- Talk: in the + menu of a chat.
- Mail: the photos button beside Attach from Files.
- Notes: the photos button in a page's toolbar.
- Spaces: From Immich beside the picture list of a picture block.

The picker has Photos, month by month, Albums and Search. Select the
photos you want, then Add (Send, Attach or Insert). They are added as if
you had picked them from your device.

### Favourites and deleting in Immich

Select photos in the picker, then:

- Favourite, or Unfavourite when they all are favourites already.
- Delete, then Delete again to confirm. The photos go to Immich's trash,
  where you can restore them for 30 days.

Both need the key's permissions (asset.update and asset.delete); without
them, the buttons do not appear and Settings, Immich says what is missing.

> Note: Photos in Immich's locked folder, archive or hidden never appear
> in the picker.

### Sending a picture to Immich

In Files, open a picture's or video's actions and select Send to
Immich. If Immich already has it, nothing is uploaded again. Open in
Immich opens it in Immich, in a new tab. Both are also under More in the
timeline's viewer.

> Note: Phone backup stays with Immich's own app.
