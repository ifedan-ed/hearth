// A decrypted picture's address for an <img>. An SVG (any XML) picture can
// carry script. In an <img> it never runs, but a blob: address belongs to
// Hearth's own origin, and "Open image in new tab" would open it there as
// a page; as data: it has no origin to act in.
export async function pictureURL(b: Blob): Promise<string> {
  if (!/xml/i.test(b.type)) return URL.createObjectURL(b)
  return new Promise((resolve, reject) => {
    const r = new FileReader()
    r.onload = () => resolve(r.result as string)
    r.onerror = () => reject(r.error ?? new Error('The picture could not be read'))
    r.readAsDataURL(b)
  })
}
