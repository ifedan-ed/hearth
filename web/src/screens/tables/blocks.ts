// The work of a block of cells: the text a copy holds, and what a pasted
// text changes. Loaded after the grid is shown (late.ts).
import type { Change, GridCol } from './Grid'
import { blockText, parseBlock, parseCell } from './parse'
import type { RowStore } from './rows'

/** A block of cells by its edges, all included: rows and shown columns. */
export type Range = { r0: number; r1: number; c0: number; c1: number }

// copyBlock is the cells of a block as a spreadsheet pastes them.
export function copyBlock({ r0, r1, c0, c1 }: Range, text: (r: number, c: number) => string): string {
  const cells: string[][] = []
  for (let r = r0; r <= r1; r++) {
    const line: string[] = []
    for (let c = c0; c <= c1; c++) line.push(text(r, c))
    cells.push(line)
  }
  return blockText(cells)
}

// pasteAt is where a pasted text goes. One cell copied into a chosen block
// fills the block; else it lands from the active cell, as many rows and
// columns as it has.
export function pasteAt(text: string, chosen: Range, active: { r: number; c: number }) {
  const block = parseBlock(text)
  const one = block.length === 1 && block[0].length === 1
  return one ? { block, one, r0: chosen.r0, r1: chosen.r1, c0: chosen.c0, span: chosen.c1 - chosen.c0 + 1 }
    : { block, one, r0: active.r, r1: active.r + block.length - 1, c0: active.c, span: 0 }
}

// pasted is what such a paste changes, the rows it adds past the last one,
// and how many values fit no cell: another kind, a row one may not change,
// past the last column.
export function pasted({ block, one, r0, r1, c0, span: wide }: ReturnType<typeof pasteAt>, cols: GridCol[], store: Pick<RowStore, 'at' | 'names'>, canAdd: boolean) {
  const changes: Change[] = []
  const fresh: Record<string, unknown>[] = []
  let left = 0
  for (let r = r0; r <= r1; r++) {
    const line = one ? block[0] : block[r - r0]
    const data: Record<string, unknown> = {}
    const span = one ? wide : line.length
    left += Math.max(0, c0 + span - cols.length)
    for (let k = 0; k < span && c0 + k < cols.length; k++) {
      const gc = cols[c0 + k]
      if (gc.builtin || gc.kind === 'calculated') continue
      const v = parseCell(gc.col, one ? line[0] : line[k], store.names)
      if (v !== undefined) data[gc.key] = v
      else left++
    }
    const n = Object.keys(data).length
    if (!n) continue
    const row = store.at(r)
    if (row?.canEdit) changes.push({ row, data })
    else if (!row && canAdd) fresh.push(data)
    else left += n
  }
  return { changes, fresh, left }
}
