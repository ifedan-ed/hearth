// What the PDF tools accept when picking from Files (the pickers
// themselves are Files' own, screens/files/pick.tsx).
import { type Item } from '../files/fapi'

export const isPicture = (it: Item) => /\.(png|jpe?g|tiff?|gif|bmp)$/i.test(it.name)
export const isPdfItem = (it: Item) => /\.pdf$/i.test(it.name) || it.mime === 'application/pdf'
