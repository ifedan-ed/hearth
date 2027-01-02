# Photos

Photos shows all the pictures and videos in your files, newest first, by
the day each was taken. Photos are ordinary files: the timeline reads
them where they are and never copies or moves them. A folder in Files
can show its own pictures the same way.

If you connect your own Immich, you can also look through it here, pick
its photos in Talk, Mail, Notes and Spaces, and send pictures from Files
to it (see [Immich](#immich)).

## The timeline

Open Photos from the app menu.

![Photos, with the pictures in Files by day.](../images/photos-timeline.png)

Each picture is placed by the date and time it was taken, in the time
zone where it was taken.

Scroll to move through time, or drag the scrubber of years and months
down the side to jump. Blurred previews show first and sharpen as the
pictures load.

Some photos carry a mark:

- LIVE: a Live Photo, the still picture and its short video together.
- RAW: a RAW file and the JPEG beside it, shown as one photo. Moved away
  from the JPEG or given another name, the RAW is a photo of its own.

Each such pair is deleted and restored together.

A new picture shows at the date it was taken as soon as it is uploaded,
whether from the browser, the desktop or phone app, or WebDAV.

## Uploading photos and videos

1. In Photos, select Upload. On a phone it is the arrow at the top
   right.
2. Select Upload to Files › Photos to put them in the Photos folder at
   the top of your files, or Choose folder… for another folder.
3. Pick the photos and videos on your device.

![Upload in Photos, with the folder it goes to.](../images/photos-upload.png)

If you have no Photos folder, Upload asks for the folder first. The
transfers show at the bottom of the page, and each photo appears at the
date it was taken.

## A folder's pictures as a timeline

1. Open a folder in Files.
2. Select Timeline at the top right, beside List and Grid. On a phone
   it is in the menu at the top right.

![A folder in Files shown as a timeline.](../images/photos-folder.png)

Files remembers Timeline for that folder only, on that device, also
after the folder is renamed or moved. Other folders keep showing your
list or grid, and so does a new folder given its old name. New makes and
uploads files in that folder, as it does in the list.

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

1. Open a picture and select Edit in the toolbar or under More.
2. Select a tool from the bar on the left (at the bottom on a phone).
   Resize opens first. Rotate turns, flips and straightens the picture.
   Adjust and Filters change the light and colour. Text writes on the
   picture. Colour picks a colour from the picture. Export changes the format and compresses.
3. Select Save. Save shows the size and file size before and after.
4. Choose Save as copy to keep a separate file beside the original, or
   Replace to keep the previous picture as a version.

Replace is available when you can change the original and keep the same
file format. You do not need permission to delete the original. Select
Undo in the message after replacing a picture to put it back. Later,
use Versions in the file's details.

The editor works on still pictures. If the file changes while you are
editing it, Hearth stops the save. Reopen the picture to work on the
new version.

## Resizing a picture

1. Open the picture and select Edit.
2. In Resize, leave Keep proportions on.
3. Enter Width (px) or Height (px). The other side changes to keep the
   picture's shape. For example, changing the width of a 1,600 × 1,200
   picture to 800 gives you 800 × 600 pixels.
4. Check Before and After at the top of Resize: the dimensions and the
   file size the new picture will have.
5. Select Apply, or Cancel to go back to the size you had.
6. Select Save.

To scale both sides by the same percentage, select Percentage and
enter Scale (%) or select a preset. For example, 50% halves each side
and 200% doubles it. Enlarging makes the picture bigger but adds no
detail.

To make a picture for a social site, a screen or a print, choose it in
Preset size, for example Instagram post (1080 × 1080) or Full HD
(1920 × 1080). The picture fills the size and its edges are cut evenly.
Choose Fit instead to keep the whole picture with a background around
it.
Select Pixels to see the dimensions again. If a number is missing or
outside the allowed range, switching between Pixels and Percentage
keeps your entry. Correct it or select Reset size before saving.

Reset size removes the resize and keeps your other edits. If you have
already cropped the picture, Resize works on the area inside the frame.

### Fitting the whole picture into a different shape

1. In Resize, select Pixels.
2. Clear Keep proportions.
3. Enter the width and height you need.
4. Leave Fit selected and choose a Background colour for the space
   around the picture.
5. Select Save.

For example, Fit centres a landscape photo in a square and adds space
above and below it. Fill covers the square and cuts the photo's left
and right edges. Stretch fills the square by changing the photo's
shape.

![Fitting a landscape photo into an 800 × 800 pixel square.](../images/photos-resize-fit.png)

If you started in Crop, enter your dimensions and choose Resize without
cropping before applying a crop. Entering both dimensions selects Fit.
Entering one keeps the proportions.

In Export, a width preset keeps the height you chose for Fit or Stretch.
Choose a percentage to link both dimensions to the picture again.

### Changing the file format and quality

On a computer or phone, select Export. Choose JPEG, PNG, WebP, AVIF,
GIF, BMP, TIFF or ICO. For JPEG, WebP and AVIF you can adjust Quality.
Check the estimated file size and dimensions before saving. Changing
format makes a copy.

To make a file no larger than a limit, for example for a form that
accepts up to 500 KB, select To a file size and enter Largest file (KB)
or select a preset. Hearth lowers the quality first. If that is not
enough, or the format has no quality, it makes the picture smaller.

GIF keeps 256 colours. ICO makes an icon for a website or a program:
the picture is centred on a transparent square, at 256, 128, 64, 48, 32
and 16 pixels. GIF, BMP, TIFF and ICO keep no camera or location
details, and their colours are converted to sRGB.
Under Details, you can remove the location or all camera details.
AVIF exports and redacted pictures always omit camera and location
details. JPEG fills transparent areas with white unless you choose a
Background colour in Fit.

## Rotating and flipping a picture

1. In Edit, select Rotate.
2. Select Turn left or Turn right to turn a quarter, or Flip
   horizontally or Flip vertically.
3. To turn by another angle, drag Angle or type the degrees.
   - With Corners set to Crop, the picture is cut so no empty corners
     show. This goes up to 45 degrees either way, for straightening a
     horizon.
   - With Corners set to Fill, the whole picture is kept and the picture
     grows to fit it. Choose Transparent, White, Black or another
     Corner colour. This goes up to 180 degrees either way.
4. Select Save.

JPEG has no transparency, so transparent corners are saved white.

## Writing on a picture and making a meme

1. In Files, open the picture's menu and choose Make a meme. In the
   picture editor, select Text.
2. Type the words for the top of the picture. Select Bottom to type the
   words for the bottom. Long texts break into lines by themselves.
3. Select the plus sign to put another text anywhere.
4. Drag a text to move it. Drag its round corner, or use Size, to make
   it larger or smaller.
5. Choose the colour, the Outline, and the Letters: Meme for heavy
   narrow letters, or Plain.
6. Select Save, then Save as copy to keep the picture without the text.

![A picture with a text at the top and one at the bottom.](../images/photos-meme.png)

A text you have not dragged stays at the top or bottom when the picture
is cropped and you return to Text.

> Note: Emoji and some scripts, such as Chinese, cannot be written on a
> picture. Hearth leaves them out and names them under the text.

## Picking a colour

1. In Edit, select Colour.
2. Click or tap the picture. On a computer, the colour under the pointer
   shows beside it.
3. Copy the colour as HEX, RGB or HSL.

The colour is taken from the picture as edited. Recent shows the last
colours you picked.

## Cropping a picture

1. In Edit, select Crop.
2. Select an aspect ratio, choose a Preset size such as Instagram
   portrait or A4, or enter Crop width (px) and Crop height (px) under
   Exact crop and select Apply crop.
3. Move the frame or drag a corner to choose the area to keep. For a
   fixed shape, you can drag up or down. The opposite corner stays put.
4. Select Save.

Only the part inside the frame is saved. An exact crop keeps the pixel
dimensions you entered as you move the frame. Choosing another ratio
clears the exact size. Reset undoes the crop.

## Selecting several photos

Select a photo's round mark to start selecting, select Select at the
top right of the timeline, or press and hold a photo on a phone, then
select more. The check next to a day's heading
selects the whole day, and holding Shift selects a range.

The bar that appears has Add to favourites, Archive, Hide, Download,
Send to Immich (when the key allows uploads) and Delete. Delete moves the
files to the trash in Files.

## Making a collage

1. In Files, select 2 to 16 pictures and choose Make a collage. On a
   phone it is under More actions.
2. Choose a layout and a Shape: Square, Portrait or Landscape.
3. Set the Gap between the pictures, the Round corners and the
   Background colour.
4. Drag a picture onto another to swap the two. You can also select a
   picture, select Swap, then select the other one.
5. To show another part of a picture, select it and drag it. Zoom in with
   the slider, the mouse wheel or two fingers.
6. Select Save, type a name, and select Save again.

![A collage of three photos, one of them selected.](../images/photos-collage.png)

The collage is saved as a new JPEG beside the pictures, 3000 pixels on
its longer side. The pictures themselves are not changed.

## Turning a picture into an SVG

An SVG is made of shapes instead of pixels, so it stays sharp at any
size. Logos and line drawings turn out best.

1. In Files, open the picture's menu and choose Turn into SVG.
2. Choose Logo, Line drawing (black lines, for sketches and scans)
   or Photo.
3. Change Colours and Detail. Fewer colours and less detail make a
   simpler and smaller drawing.
4. Compare it with the picture: under Show, select Picture.
5. Select Save. The SVG is saved beside the picture, which is not
   changed.

![A photo traced into an SVG, with its size in the panel.](../images/photos-svg.png)

The panel shows the size of the result, and says so when it is large:
larger than the picture, or enough to open slowly. A photo becomes a poster
of flat colours, not a sharper photo.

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

Hearth works with Immich 3.x and 4.x.

1. In Immich, open Account settings, API keys, and make a new key. Give
   it at least user.read, asset.read, asset.view, asset.download and
   album.read. Add asset.upload to send pictures to Immich, asset.update
   to mark favourites, and asset.delete to delete photos (to Immich's
   trash). Add person.read to see the people Immich knows.
2. In Hearth, open Settings, Immich.
3. Check the Address (your administrator may have filled it in), paste
   the key into API key, and select Connect.

Disconnect, on the same page, forgets the key.

> Note: Nothing from Immich is copied into Hearth. Each list is read from
> your Immich when you open it, with your key.

### Looking through your Immich

1. Open Photos.
2. Select Immich at the top left. Select Hearth to go back to the
   pictures in Files.

![Photos showing the pictures of a connected Immich, by month.](../images/photos-immich.png)

Photos remembers your choice on that device. Your Immich photos are
shown by month, newest first, with the same scrubber as the pictures in
Files. The menu beside the switch has:

- All: your Immich timeline, with your partner's photos if you show them
  in Immich.
- Favourites.
- Albums: your own and those shared with you.
- People, when your key allows it. Hidden people are left out.

If you have no Immich connected, there is no switch. Connect Immich in the
menu at the top left opens the settings. Upload is on Hearth's side only.
To put a picture from Files in Immich, see
[Sending a picture to Immich](#sending-a-picture-to-immich).

> Note: Photos in Immich's locked folder, archive or hidden never appear.

### Searching your Immich

1. Select Search Immich (the magnifying glass).
2. Type what you are looking for and press Enter.
3. Under Search by, choose Meaning ("a dog on a beach"), File name,
   Description or Text in the picture.

These are Immich's own searches. Meaning and Text in the picture appear
only if they are switched on in your Immich.

### Viewing and using a photo from Immich

Select a photo to open it. It works like the viewer for the pictures in
Files: swipe or use the arrow keys, zoom, and select Details for the date,
the camera and the place. Videos play in place, and you can skip to any
part. A live photo shows its still picture.

- Add to favourites and Delete change the photo in Immich. Delete asks
  first and moves it to Immich's trash. They appear only if your key
  allows them, and only on your own photos.
- Download saves the original file on your device. On a phone it is
  under More.
- More has Save to Files, Send in Talk and Attach to a mail. Each uses the
  original file.

To do the same with several photos, select them as in any list (see
[Selecting several photos](#selecting-several-photos)). You can save up to
200 photos to Files at once, and send or attach up to 20.

If your Immich does not answer, or no longer accepts your key, Photos says
so. The rest of Hearth is not affected.

> Note: To make albums, edit photos or see the map, use Immich itself.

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
- Delete, then Delete again to confirm. The photos go to Immich's trash.
  Immich's settings determine whether you can restore them and for how long.

Both need the key's permissions (asset.update and asset.delete); without
them, the buttons do not appear and Settings, Immich says what is missing.

> Note: Photos in Immich's locked folder, archive or hidden never appear
> in the picker.

### Sending a picture to Immich

In Files, open a picture's or video's actions and select Send to
Immich. In Photos, open the picture and select More, Send to Immich.
If the same file is already there, Hearth shows Already in Immich.
Immich keeps one copy. When you send several pictures from Photos,
Hearth counts new pictures, duplicates and failed transfers separately.
Each file can be up to 20 GiB.

If Send to Immich is missing, check Settings, Immich. A key with
read access only lets you pick photos. To send files, disconnect
and connect again with a key that has asset.upload permission.

A new photo can arrive before Immich makes its thumbnail. If you open the
photo picker straight away, Hearth gives Immich a few seconds to finish.
If a thumbnail is still missing, reopen the picker once Immich has
processed the upload.

> Note: Phone backup stays with Immich's own app.
