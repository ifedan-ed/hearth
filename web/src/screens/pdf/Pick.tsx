// What the PDF tools accept when picking from Files (the pickers
// themselves are Files' own, screens/files/pick.tsx).
import { type Item } from '../files/fapi'
import { pdfApi } from './api'

export const isPicture = (it: Item) => /\.(png|jpe?g|tiff?|gif|bmp)$/i.test(it.name)
// What a new PDF's pages, a watermark and a stamped mark also take: the
// server turns phones' and the web's own kinds into one a page holds.
export const isPagePicture = (it: Item) => isPicture(it) || /\.(heic|heif|webp|avif)$/i.test(it.name)
export const isPdfItem = (it: Item) => /\.pdf$/i.test(it.name) || it.mime === 'application/pdf'
/** The PDFs used last, for a picker of PDFs. */
export const recentPdfs = () => pdfApi.recent()
