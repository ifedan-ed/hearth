# The call's icons

Hearth's own line icons for calls and meetings, for the web and the phone
apps alike. The web draws the same paths from ../lineIcons.tsx;
lineIcons.test.ts fails when a file here differs. Change both together.

- Grid: 24 by 24. Lines 1.5 wide, round ends and corners, nothing filled.
- Colour: `currentColor`, so an icon takes the colour of its button.
- Size in a call's round button (56): 24. Beside a name: 16.
- hangUp is the phone, turned by 135 degrees (a `transform` in the file).

| File | Used for |
| --- | --- |
| `sketch.svg` | Whiteboard |
| `micOn.svg` | Microphone on (Mute) |
| `micOff.svg` | Microphone off (Unmute) |
| `video.svg` | Camera on; a video call |
| `videoOff.svg` | Camera off |
| `cameraFlip.svg` | Switch camera |
| `screenShare.svg` | Share screen |
| `hand.svg` | Raise hand |
| `people.svg` | Breakout rooms |
| `chat.svg` | Meeting chat |
| `devices.svg` | Devices |
| `gridView.svg` | Grid view |
| `speakerView.svg` | Speaker view |
| `expand.svg` | Open the call |
| `shrink.svg` | Minimise the call |
| `lock.svg` | Encrypted end to end |
| `shareSound.svg` | Speaker; a shared screen with sound |
| `chevronDown.svg` | Choose a device |
| `chevronLeft.svg` | Previous page |
| `chevron.svg` | Next page |
| `phone.svg` | A voice call |
| `hangUp.svg` | Leave, Decline |

Drawn for Hearth; not taken from another set. Copyright (c) 2026 Hearth
contributors, under Hearth's licence (LICENSE at the root of the
repository, AGPL-3.0-or-later).
