// The rows engine's side of the API (internal/tables), shared by the
// Tables app and Spaces' lists and libraries: the types of columns, values
// and views (generated from the server's OpenAPI document) and the names
// of the column kinds and built-in values. Every rule is the server's.
import { api, type Schemas } from '../../api/client'

export type Column = Schemas['Column']
export type ColumnSettings = Schemas['ColumnSettings']
export type Filter = Schemas['Filter']
export type Sort = Schemas['Sort']
export type Row = Schemas['Row']
// The shape of a view in Spaces' shared routes: a library's, or a list's
// whose filters all hold.
export type SimpleView = Schemas['SpaceView']

// The kinds of column, in the order the "Add column" dialog offers them,
// with their names.
export const columnKinds: { kind: Column['kind']; name: string }[] = [
  { kind: 'text', name: 'Single line of text' },
  { kind: 'note', name: 'Multiple lines of text' },
  { kind: 'number', name: 'Number' },
  { kind: 'currency', name: 'Currency' },
  { kind: 'boolean', name: 'Yes/No' },
  { kind: 'date', name: 'Date' },
  { kind: 'datetime', name: 'Date and time' },
  { kind: 'choice', name: 'Choice' },
  { kind: 'multichoice', name: 'Multiple choice' },
  { kind: 'person', name: 'Person' },
  { kind: 'lookup', name: 'Lookup' },
  { kind: 'url', name: 'Hyperlink' },
  { kind: 'email', name: 'Email' },
  { kind: 'phone', name: 'Phone' },
  { kind: 'rating', name: 'Rating' },
  { kind: 'calculated', name: 'Calculated' },
]

// The values every row has without a column (a list's or a table's), by
// key, with their names.
export const rowBuiltIns: Record<string, string> = { id: 'ID', created: 'Created', modified: 'Modified', created_by: 'Created by', modified_by: 'Modified by' }

// The conditions of a filter, as its chip and the Filter dialog name them.
export const filterOps: { op: Filter['op']; name: string }[] = [
  { op: 'eq', name: 'is' }, { op: 'ne', name: 'is not' }, { op: 'contains', name: 'contains' },
  { op: 'lt', name: 'is less than' }, { op: 'gt', name: 'is more than' }, { op: 'le', name: 'is at most' }, { op: 'ge', name: 'is at least' },
  { op: 'empty', name: 'is empty' }, { op: 'notempty', name: 'is not empty' },
]

// ------------------------------------------------------------------ app --

export type Table = Schemas['Table']
export type View = Schemas['TableView']
export type Where = Schemas['Where']
export type Page = Schemas['RowsPage']
export type Summary = Schemas['Summary']
export type RowChange = Schemas['RowChange']
export type TableEdit = Schemas['TableEdit']
export type ViewEdit = Schemas['TableViewEdit']

// The web app's addresses of the Tables app.
export const tablesHref = '/tables'
export const tableHref = (id: number, view?: number) => `/tables/${id}${view ? `?view=${view}` : ''}`

// A window's choices beyond its view: the filters, sorts and grouping
// shown but not saved yet, and a search. Undefined keeps the view's.
export type Ask = { view?: number; where?: Where; sort?: Sort[]; group?: string; q?: string }

function params(a: Ask, extra: Record<string, string | number | undefined> = {}) {
  const p = new URLSearchParams()
  if (a.view) p.set('view', String(a.view))
  if (a.where) p.set('where', JSON.stringify(a.where))
  if (a.sort) p.set('sort', JSON.stringify(a.sort))
  if (a.group !== undefined) p.set('group', a.group || '-')
  if (a.q) p.set('q', a.q)
  for (const [k, v] of Object.entries(extra)) if (v !== undefined && v !== '') p.set(k, String(v))
  return p.toString()
}

// exportHref is a view's rows as a file (GET /tables/{id}/export): what
// the grid shows (its unsaved filters, sorts and columns too), times in
// the reader's own zone.
export function exportHref(id: number, a: Ask, columns: string[], format: 'csv' | 'xlsx') {
  return `/api/v1/tables/${id}/export?${params(a, { columns: columns.join(','), format, tz: Intl.DateTimeFormat().resolvedOptions().timeZone })}`
}

// tapi is the Tables app's API (internal/httpapi/tables.go).
export const tapi = {
  tables: () => api<{ tables: Table[] }>('GET', '/tables').then((r) => r.tables),
  create: (e: TableEdit) => api<Table>('POST', '/tables', e),
  table: (id: number) => api<Table>('GET', `/tables/${id}`),
  change: (id: number, e: TableEdit) => api<Table>('PUT', `/tables/${id}`, e),
  remove: (id: number) => api('DELETE', `/tables/${id}`),
  /** A window: the first (with the total), one after a window's next, or one at a position. */
  rows: (id: number, a: Ask, at: { offset?: number; after?: string; limit?: number } = {}) =>
    api<Page>('GET', `/tables/${id}/rows?${params(a, { offset: at.after ? undefined : at.offset, after: at.after, limit: at.limit })}`),
  summary: (id: number, a: Ask, summary?: Record<string, string>) =>
    api<Summary>('GET', `/tables/${id}/summary?${params(a, { summary: summary ? JSON.stringify(summary) : undefined })}`),
  row: (id: number, row: number) => api<Row>('GET', `/tables/${id}/rows/${row}`),
  add: (id: number, rows: Record<string, unknown>[]) => api<{ rows: Row[] }>('POST', `/tables/${id}/rows`, { rows }).then((r) => r.rows),
  patch: (id: number, changes: RowChange[]) => api<{ rows: Row[] }>('PATCH', `/tables/${id}/rows`, { changes }).then((r) => r.rows),
  removeRows: (id: number, ids: number[]) => api('POST', `/tables/${id}/rows/delete`, { ids }),
  versions: (id: number, row: number) => api<{ versions: Schemas['RowVersion'][] }>('GET', `/tables/${id}/rows/${row}/versions`).then((r) => r.versions),
  saveView: (id: number, view: number, e: ViewEdit) =>
    view ? api<View>('PUT', `/tables/${id}/views/${view}`, e) : api<View>('POST', `/tables/${id}/views`, e),
  removeView: (id: number, view: number) => api('DELETE', `/tables/${id}/views/${view}`),
  removeColumn: (id: number, col: number) => api('DELETE', `/tables/${id}/columns/${col}`),
  grants: (id: number) => api<{ grants: Schemas['Grant'][] }>('GET', `/tables/${id}/permissions`).then((r) => r.grants),
  setGrants: (id: number, grants: Schemas['Grant'][], before: Schemas['Grant'][]) =>
    api<{ grants: Schemas['Grant'][] }>('PUT', `/tables/${id}/permissions`, { grants, before }).then((r) => r.grants),
}

// The most rows one request writes (internal/tables MaxBatch); more go in
// several.
export const MOST = 1000

// filled is a filter with what its fields show: Yes/No shows Yes before it
// is touched.
export function filled(w: Where, columns: Column[]): Where {
  return { ...w, filters: w.filters.map((f) => !f.value && f.op !== 'empty' && f.op !== 'notempty' && columns.find((c) => c.key === f.column)?.kind === 'boolean'
    ? { ...f, value: 'true' } : f) }
}

// isPerson is whether a column's values are people: a Person column's, and
// the built-in Created by and Modified by.
export const isPerson = (key: string, columns: Column[]) =>
  key in rowBuiltIns ? key.endsWith('_by') : columns.find((c) => c.key === key)?.kind === 'person'

// viewEdit is a view as the server takes it back (to save a change).
export function viewEdit(v: View): ViewEdit {
  return { title: v.title, kind: v.kind, personal: v.mine, columns: v.columns, where: v.where, sort: v.sort, groupBy: v.groupBy, settings: v.settings, isDefault: v.isDefault }
}

// The colours a choice may be drawn in: the server's list
// (internal/tables/cols ChoiceColours, the same names in the same order),
// each a soft fill and its text in tables.css, for light and dark.
export const choiceColours = ['blue', 'teal', 'green', 'yellow', 'orange', 'red', 'pink', 'purple', 'gray'] as const
export const colourNames: Record<string, string> = { blue: 'Blue', teal: 'Teal', green: 'Green', yellow: 'Yellow', orange: 'Orange', red: 'Red',
  pink: 'Pink', purple: 'Purple', gray: 'Gray' }

// colourOf is a choice's colour: the one picked for it, else the palette's
// for its place among the choices (so a new column is coloured at once).
export function colourOf(col: Pick<Column, 'settings'>, choice: string): string {
  const picked = col.settings?.colors?.[choice]
  if (picked) return picked
  const i = (col.settings?.choices ?? []).indexOf(choice)
  return choiceColours[(i < 0 ? 0 : i) % choiceColours.length]
}
