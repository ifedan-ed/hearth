// keptPage reads the page a PDF was last seen at in this tab (0: none), or
// keeps it: coming back to the PDF shows that page.
export function keptPage(id: number, page?: number): number {
  const key = 'hearth-pdf-page:' + id
  try {
    if (page) sessionStorage.setItem(key, String(page))
    return Number(sessionStorage.getItem(key)) || 0
  } catch {
    return 0
  }
}
