// What a message can carry beside its text (docs/talk-format.md,
// "Pictures, GIFs and comics"): types only, so the screen's chunk gains
// nothing; the code that draws and sends them is media/'s own chunks.

// Gif is a GIF or sticker from GIPHY, named by GIPHY's own addresses
// (GIPHY's rules: its media are loaded from GIPHY, unchanged).
export type Gif = { kind: 'gif' | 'sticker'; id: string; title: string; webp: string; w: number; h: number; page: string }

// Pic is a picture sealed into the chat (a sticker from a pack, a comic):
// the room's attachment and the key that opens it.
export type Pic = { id: number; key: string; mime: string; w: number; h: number; name: string }

// Xkcd is a comic card's words (its picture is the message's pic).
export type Xkcd = { num: number; title: string; alt: string }

// Rich is a message's media: one of them.
export type Rich = { gif?: Gif; pic?: Pic; xkcd?: Xkcd; sticker?: boolean }
