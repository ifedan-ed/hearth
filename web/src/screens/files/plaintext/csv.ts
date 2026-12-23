// A .csv or .tsv file's rows for the table it is shown as: commas, tabs or
// semicolons (what the first line has most of), quoted fields with their
// line ends and doubled quotes. Reading stops at the bound, so a large file
// costs what is shown of it.
export type Csv = { rows: string[][]; more: boolean }

/** CELLS and ROWS bound what is drawn: a browser lays out a table whole. */
export const ROWS = 1000
export const CELLS = 20_000

export function readCsv(text: string, rows = ROWS, cells = CELLS): Csv {
  const first = text.slice(0, 4096).split('\n', 1)[0].replace(/"[^"]*"/g, '')
  const by = [',', '\t', ';'].sort((a, b) => first.split(b).length - first.split(a).length)[0]
  const out: string[][] = []
  let row: string[] = [], cell = '', quoted = false, count = 0
  const end = () => { row.push(cell); cell = ''; count++ }
  for (let i = 0; i < text.length; i++) {
    const c = text[i]
    if (quoted) {
      if (c !== '"') cell += c
      else if (text[i + 1] === '"') { cell += c; i++ }
      else quoted = false
    } else if (c === '"' && cell === '') quoted = true
    else if (c === by) end()
    else if (c === '\n') {
      end()
      out.push(row)
      row = []
      if ((out.length >= rows || count >= cells) && i < text.length - 1) return { rows: out, more: true }
    } else if (c !== '\r') cell += c
    // One endless line, or a quote that never closes.
    if (count >= cells || cell.length > 100_000) { end(); out.push(row); return { rows: out, more: i < text.length - 1 } }
  }
  if (cell || row.length) { end(); out.push(row) }
  return { rows: out, more: false }
}

/** isCsv says whether a file is shown as a table. */
export const isCsv = (name: string) => /\.(csv|tsv)$/i.test(name)
