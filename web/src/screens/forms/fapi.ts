// Forms' API (internal/httpapi/forms.go) and the small helpers its
// screens share: the question kinds in words, the tests a rule may make
// of each kind (the server's opsOf, internal/forms body.go), new ids, and
// a new question of a kind, the choice Other and a quiz's answer key.
import { api, type Schemas } from '../../api/client'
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

export const fapi = {
  list: async () => (await api<Schemas['FormsList']>('GET', '/forms')).forms ?? [],
  create: (title: string) => api<Form>('POST', '/forms', { title }),
  get: (id: number) => api<Form>('GET', `/forms/${id}`),
  save: (id: number, f: Schemas['FormSave']) => api<Form>('PUT', `/forms/${id}`, f),
  settings: (id: number, s: Settings) => api<Form>('PUT', `/forms/${id}/settings`, s),
  remove: (id: number) => api('DELETE', `/forms/${id}`),
  people: async (id: number) => (await api<Schemas['FormPeople']>('GET', `/forms/${id}/people`)).grants ?? [],
  setPeople: async (id: number, grants: Grant[]) => (await api<Schemas['FormPeople']>('PUT', `/forms/${id}/people`, { grants })).grants ?? [],
  summary: (id: number) => api<Summary>('GET', `/forms/${id}/summary`),
  /** A quiz's scores shown to those who answered (or hidden again). */
  release: (id: number, released: boolean) => api<Form>('PUT', `/forms/${id}/scores`, { released }),
  /** The header picture: an upload, a picture of one's Files, or none. */
  header: (id: number, file: Blob) => api<Form>('PUT', `/forms/${id}/header`, undefined, { raw: file, type: 'application/octet-stream' }),
  headerFromFiles: (id: number, path: string) => api<Form>('PUT', `/forms/${id}/header/file`, { path }),
  removeHeader: (id: number) => api<Form>('DELETE', `/forms/${id}/header`),
}

/** The form's address as a QR code, drawn by the server. */
export const qrHref = (id: number, format: 'svg' | 'png', download = false) =>
  `/api/v1/forms/${id}/qr?format=${format}${download ? '&download=true' : ''}`

/** The choice a single or multiple choice question offers with its Other switch (the server's OtherChoice). */
export const otherChoice = 'Other'

/** The kinds an answer key fits (the server's scorable). */
export const scorable = (k: Kind) => k === 'single' || k === 'dropdown' || k === 'multiple' || k === 'short' || k === 'number'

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

// retype changes a question's kind, keeping its title, help, rule and
// whatever the new kind can use (its choices between the choice kinds).
export function retype(q: Question, kind: Kind): Question {
  const fresh = newQuestion(kind, q.title)
  const choiceKinds: Kind[] = ['single', 'multiple', 'dropdown', 'grid', 'ranking']
  const keeps = choiceKinds.includes(kind) && q.choices?.length && (kind !== 'ranking' || q.choices.length >= 2)
  return {
    ...fresh, id: q.id, help: q.help, required: q.required, showIf: q.showIf, columns: q.columns,
    choices: keeps ? q.choices : fresh.choices,
    other: (kind === 'single' || kind === 'multiple') && q.other ? true : undefined,
  }
}
