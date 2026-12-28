// What a message can carry beside its text (docs/talk-format.md,
// "Pictures, GIFs and comics"): types, and what a send says of them; the
// screen's chunk gains nothing, and the code that draws and sends them is
// media/'s own chunks.

// Gif is a GIF or sticker from GIPHY, named by GIPHY's own addresses
// (GIPHY's rules: its media are loaded from GIPHY, unchanged).
export type Gif = { kind: 'gif' | 'sticker'; id: string; title: string; webp: string; w: number; h: number; page: string }

// Pic is a picture sealed into the chat (a sticker from a pack, a comic):
// the room's attachment and the key that opens it.
export type Pic = { id: number; key: string; mime: string; w: number; h: number; name: string }

// StickerRef names a sticker of a pack brought in from Telegram
// (docs/talk-format.md, "A sticker from a pack"): the server's own
// picture of it, by id, with the pack it is from. The message's pic then
// carries only the layout (id 0, an empty key, the size, the emoji as its
// name): nothing is sealed into the chat for it.
export type StickerRef = { id: number; set: number; animated?: boolean }

// Xkcd is a comic card's words (its picture is the message's pic).
export type Xkcd = { num: number; title: string; alt: string }

// FileRef is a file sealed into the chat (a document, a video, a picture
// too large to show inline): the room's attachment, its key, and what the
// sender's device measured (w and h for a video).
export type FileRef = { id: number; key: string; mime: string; name: string; size: number; w?: number; h?: number }

// Voice is a voice message: a sealed attachment of recorded sound, its
// length in seconds and its loudness in 48 steps (0 to 255, base64), for
// the waveform drawn before it is fetched.
export type Voice = { id: number; key: string; mime: string; dur: number; wave: string }

// Card is a rich link to something in Hearth (a file shared from Files,
// a new document, a whiteboard, a Notes page, a task, an event, a Deck
// card, a conversation): what it is, how it is called and where it opens.
// file: the file's id when it is one (the details' Files list it).
// path and by: the file's place in its owner's Files, and who that is. A
// member opens the file by its id, which finds its place in their own
// Files (opening.tsx); a whiteboard opens in its editor for anyone who may
// change it.
// shares: in a chat with people of other servers, the share each of them was
// given, by address; home: whose file it is, on a card from another server.
export type Card = { kind: CardKind; title: string; sub?: string; url: string; file?: number; mime?: string; path?: string; by?: number; shares?: Record<string, string>; home?: { by: string; file: number } }
export type CardKind = 'file' | 'document' | 'sketch' | 'note' | 'task' | 'event' | 'deck' | 'talk' | 'link'

// Rich is a message's media: one of them. sticker: true marks a pic as a
// sticker sealed into the chat (an uploaded pack's); a StickerRef names a
// pack's sticker kept by the server.
export type Rich = { gif?: Gif; pic?: Pic; xkcd?: Xkcd; sticker?: boolean | StickerRef; file?: FileRef; voice?: Voice; card?: Card; preview?: LinkPreview; fwdBy?: string }

// fwdBy (the media chunk draws it, not a payload field of Rich): a forwarded
// message's "Forwarded from" line, from the message's own fwd.

// LinkPreview is a link's preview as the sender's device made it (the
// apps fetch the page themselves; docs/talk-format.md, "A link's
// preview"): drawn as a card under the words; pic, the page's picture,
// is sealed into the room like any file. Nothing is fetched from the page.
export type LinkPreview = { url: string; title?: string; text?: string; site?: string; pic?: FileRef }

// mediaKind is the chat details' section a message with this media is
// listed in (talk_media), or none.
export function mediaKind({ voice, pic, sticker, xkcd, file, card }: Rich): 'media' | 'file' | 'voice' | undefined {
  if (voice) return 'voice'
  if ((pic && !sticker && !xkcd) || /^(image|video)\//.test(file?.mime ?? '')) return 'media'
  if (file || /^(file|document|sketch)$/.test(card?.kind ?? '')) return 'file'
}

/** Marks is what a send tells the server of a message's media: the section
 * that lists it, and the files sealed into the chat for it, which go when
 * the message expires. */
export type Marks = { media?: string; files?: number[] }

export function marks(r: Rich): Marks {
  return { media: mediaKind(r), files: [r.pic, r.file, r.voice, r.preview?.pic].flatMap((f) => f?.id || []) }
}
