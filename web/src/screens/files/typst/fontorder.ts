// The order the preview adds its fonts in. typst breaks a tie between
// two equally good faces (weight 500 asked for, 400 and 600 there) by the
// order it found them in, and the server's typst finds the bundled fonts
// in the order their folder lists them (internal/typst, loadFonts), which
// is not sorted. The server says that order (GET /typst/fonts); the
// preview follows it, so it picks the face the exported PDF will have.

// serverOrder puts fonts in the server's order; fonts the server does not
// name (export off) follow in their own order.
export function serverOrder<T extends { file: string }>(fonts: T[], order: string[]): T[] {
  const at = new Map(order.map((f, i) => [f, i]))
  return fonts.map((f, i) => ({ f, k: at.get(f.file) ?? order.length + i })).sort((a, b) => a.k - b.k).map((x) => x.f)
}
