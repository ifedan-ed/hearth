// Forms' API (internal/httpapi/forms.go) and the small helpers its
// screens share: the question kinds in words, the tests a rule may make
// of each kind (the server's opsOf, internal/forms body.go), new ids, a
// new question of a kind and the choice Other.
import { api, ApiError, csrfToken, type Schemas } from '../../api/client'
import type { IconName } from '../../ui/icons'

export type Form = Schemas['FormsForm']
export type Brief = Schemas['FormsBrief']
export type Body = Schemas['FormsBody']
export type Section = Schemas['FormsSection']
export type Question = Schemas['FormsQuestion']
export type Rule = Schemas['FormsRule']
export type Condition = Schemas['FormsCondition']
export type Settings = Schemas['FormsSettings']
export type Summary = Schemas['FormsSummary']
export type QuestionSum = Schemas['FormsQuestionSum']
export type Kind = Question['kind']
export type Grant = Schemas['Grant']

// put saves; leaving when the page may be going away: such a request must
// outlive it (fetch's keepalive, which api() lacks and which takes 64 KB
// at most), or a phone drops it with the page.
async function put(path: string, body: unknown, leaving: boolean): Promise<Form> {
  const text = JSON.stringify(body)
  if (!leaving || new Blob([text]).size > 60_000) return api<Form>('PUT', path, body)
  const res = await fetch('/api/v1' + path, {
    method: 'PUT', body: text, keepalive: true, credentials: 'same-origin', headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrfToken() },
  })
  const data = await res.json().catch(() => ({}))
  if (!res.ok) throw new ApiError(res.status, data.code ?? 'error', data.message ?? '')
  return data
}

export const fapi = {
  list: async () => (await api<Schemas['FormsList']>('GET', '/forms')).forms ?? [],
  create: (title: string) => api<Form>('POST', '/forms', { title }),
  get: (id: number) => api<Form>('GET', `/forms/${id}`),
  save: (id: number, f: Schemas['FormSave'], leaving = false) => put(`/forms/${id}`, f, leaving),
  settings: (id: number, s: Settings, leaving = false) => put(`/forms/${id}/settings`, s, leaving),
  remove: (id: number) => api('DELETE', `/forms/${id}`),
  people: async (id: number) => (await api<Schemas['FormPeople']>('GET', `/forms/${id}/people`)).grants ?? [],
  setPeople: async (id: number, grants: Grant[], before: Grant[]) => (await api<Schemas['FormPeople']>('PUT', `/forms/${id}/people`, { grants, before })).grants ?? [],
  summary: (id: number) => api<Summary>('GET', `/forms/${id}/summary`),
  /** A quiz's scores shown to those who answered (or hidden again). */
  release: (id: number, released: boolean) => api<Form>('PUT', `/forms/${id}/scores`, { released }),
  /** The header picture: an upload, a picture of one's Files, or none. */
  header: (id: number, file: Blob) => api<Form>('PUT', `/forms/${id}/header`, undefined, { raw: file, type: 'application/octet-stream' }),
  headerFromFiles: (id: number, path: string) => api<Form>('PUT', `/forms/${id}/header/file`, { path }),
  removeHeader: (id: number) => api<Form>('DELETE', `/forms/${id}/header`),
}

/** The choice a single or multiple choice question offers with its Other switch (the server's OtherChoice). */
export const otherChoice = 'Other'

export const formHref = (id: number, tab: 'questions' | 'answers' | 'settings' = 'questions') =>
  tab === 'questions' ? `/forms/${id}` : `/forms/${id}/${tab}`

// The kinds in the editor's order, with their names and icons (the
// editor's Add question menu and each closed question's line).
export const kinds: { id: Kind; name: string; icon: IconName }[] = [
  { id: 'short', name: 'Short answer', icon: 'text' }, { id: 'long', name: 'Paragraph', icon: 'alignLeft' },
  { id: 'single', name: 'One choice', icon: 'circleCheck' }, { id: 'multiple', name: 'Several choices', icon: 'checkSquare' },
  { id: 'dropdown', name: 'Dropdown', icon: 'chevronDown' }, { id: 'scale', name: 'Linear scale', icon: 'tune' },
  { id: 'rating', name: 'Rating', icon: 'star' }, { id: 'grid', name: 'Choice grid', icon: 'grid' },
  { id: 'ranking', name: 'Ranking', icon: 'listOrdered' }, { id: 'number', name: 'Number', icon: 'sigma' },
  { id: 'email', name: 'Email', icon: 'mail' }, { id: 'phone', name: 'Phone', icon: 'phone' },
  { id: 'date', name: 'Date', icon: 'calendar' }, { id: 'time', name: 'Time', icon: 'clock' },
  { id: 'file', name: 'File upload', icon: 'upload' },
]
const kindOf = (k: Kind) => kinds.find((x) => x.id === k)
export const kindName = (k: Kind) => kindOf(k)?.name ?? k
export const kindIcon = (k: Kind): IconName => kindOf(k)?.icon ?? 'form'

type Op = Condition['op']

// opsOf are the tests a rule may make of a kind's answer, with their
// words for that kind.
export function opsOf(kind: Kind): { op: Op; name: string }[] {
  const given: { op: Op; name: string }[] = [{ op: 'answered', name: 'is answered' }, { op: 'empty', name: 'is not answered' }]
  switch (kind) {
    case 'single': case 'dropdown':
      return [{ op: 'is', name: 'is' }, { op: 'not', name: 'is not' }, ...given]
    case 'multiple':
      return [{ op: 'contains', name: 'includes' }, { op: 'not', name: 'does not include' }, ...given]
    case 'number': case 'scale': case 'rating':
      return [{ op: 'is', name: 'is' }, { op: 'not', name: 'is not' }, { op: 'gt', name: 'is more than' }, { op: 'lt', name: 'is less than' }, ...given]
    case 'date': case 'time':
      return [{ op: 'is', name: 'is' }, { op: 'not', name: 'is not' }, { op: 'gt', name: 'is after' }, { op: 'lt', name: 'is before' }, ...given]
    case 'short': case 'long': case 'email': case 'phone':
      return [{ op: 'is', name: 'is' }, { op: 'not', name: 'is not' }, { op: 'contains', name: 'contains' }, ...given]
  }
  return given
}

// newId is an id for a section or question: lowercase letters and
// digits, as the server takes (^[a-z0-9]{1,16}$).
export function newId(prefix: 'q' | 's'): string {
  return prefix + Math.random().toString(36).slice(2, 10).replace(/[^a-z0-9]/g, '')
}

// newQuestion is a question of a kind, with what that kind needs to be
// saved (choices, a scale's ends, a grid's rows).
export function newQuestion(kind: Kind, title = ''): Question {
  const q: Question = { id: newId('q'), kind, title }
  switch (kind) {
    case 'single': case 'multiple': case 'dropdown':
      q.choices = ['Option 1']
      break
    case 'scale':
      q.min = 1
      q.max = 5
      break
    case 'grid':
      q.rows = ['Row 1']
      q.choices = ['Column 1']
      break
    case 'ranking':
      q.choices = ['Item 1', 'Item 2']
      break
    case 'file':
      q.maxMb = 10
      break
  }
  return q
}
