// What a drop or a folder pick hands over, taken before anything waits:
// a DataTransfer is emptied once its drop event returns, so its items
// are read in the handler itself, by this small module that Home's
// first page chunk can carry without the uploader (uploads.tsx, loaded
// after). The walk of a dropped folder happens later, in uploads.tsx.

/** One dropped thing: a folder's entry, or a file (with its entry when it has one). */
export type Captured = { entry: FileSystemEntry | null; file: File | null }

/** The drop's items, read now. A dropped file is taken from its item
 * (getAsFile) and only a folder is walked by its entry: Safari gives a
 * File not read from disk an entry whose file() fails with NotFoundError. */
export function captureDrop(dt: DataTransfer): Captured[] {
  const items = Array.from(dt.items ?? []).filter((i) => i.kind === 'file')
  if (!items.length) return Array.from(dt.files ?? []).map((f) => ({ entry: null, file: f }))
  return items.map((i) => ({ entry: i.webkitGetAsEntry?.() ?? null, file: i.getAsFile() }))
}

/** Whether a drag carries files or folders (not text or Hearth's own rows). */
export const carriesFiles = (dt: DataTransfer | null) => !!dt && Array.from(dt.types).includes('Files')

/**
 * Whether this browser can pick a whole folder (input webkitdirectory).
 * Desktop browsers and Android's Chrome can; iOS and iPadOS Safari have
 * the attribute but open the photo and file picker for files only, so
 * there the choice is not offered at all rather than offered broken.
 */
export function canPickFolders(): boolean {
  if (typeof document === 'undefined') return false
  if (!('webkitdirectory' in document.createElement('input'))) return false
  const ua = navigator.userAgent
  const ios = /iPad|iPhone|iPod/.test(ua) || (/Macintosh/.test(ua) && navigator.maxTouchPoints > 1)
  return !ios
}

/** A folder handle as the File System Access API gives it (Chromium). */
export type DirHandle = {
  kind: 'directory'; name: string
  values: () => AsyncIterable<DirHandle | { kind: 'file'; name: string; getFile: () => Promise<File> }>
}

type Picker = (o: object) => Promise<DirHandle>
const picker = () => (typeof window === 'undefined' ? undefined : (window as unknown as { showDirectoryPicker?: Picker }).showDirectoryPicker)

/**
 * pickFolder opens the best folder picker this browser has, inside the
 * click's handler: the File System Access API's where there is one
 * (Chromium on computers; unlike input webkitdirectory it lists empty
 * sub-folders too, and is walked as it goes up), else the given
 * webkitdirectory input, clicked at once (Safari and Firefox let an input
 * open only straight from the click). take gets the folder picked.
 */
export function pickFolder(input: HTMLInputElement | null, take: (h: DirHandle) => void) {
  const pick = picker()
  if (!pick) {
    input?.click()
    return
  }
  pick.call(window, { mode: 'read' }).then(take, (e) => {
    // AbortError: the person closed the picker. Anything else (a policy
    // refusing the API): the input.
    if (!(e instanceof DOMException && e.name === 'AbortError')) input?.click()
  })
}
