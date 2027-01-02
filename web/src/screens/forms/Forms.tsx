// Forms (internal/forms): forms people fill in on a phone or a computer,
// signed in or through a link, whose answers are rows of a table. Home
// is a grid of one's forms as cards with New; a form opens on three tabs:
// Questions (the editor), Answers (the summary, the table) and Settings
// (who may answer, when, how many).
//
// Routes: /forms (Home), /forms/<id> (Questions), /forms/<id>/answers,
// /forms/<id>/settings, and /forms/answer/<token>: the fill page's way
// through sign-in (a form for signed-in people sends a stranger here; the
// web app signs them in, then this goes back to the fill page).
import { Suspense, useCallback, useEffect, useRef, useState, type CSSProperties, type MouseEvent, type RefObject } from 'react'
import { lazyScreen, type ScreenProps } from '../../shell/modules'
import { useData } from '../../lib/data'
import { Link, match, navigate } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { Icon } from '../../ui/icons'
import { AppFrame } from '../../ui/layout'
import { NoAccess } from '../../shell/noaccess'
import { useRows } from '../../ui/find'
import { Badge, Button, Dialog, Empty, ErrorText, Field, IconButton, Loading, Page, toast, useAction } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
import { BackButton } from '../../ui/BackButton'
import { Editor } from './Editor'
import { fapi, formHref, type Brief, type Form, type Settings } from './fapi'
import './forms.css'

// The Answers and Settings tabs are in the parts' chunk (parts.ts): the
// editor, where a form opens, draws without them.
const Answers = lazyScreen(async () => ({ default: (await import('./parts')).Answers }))
const FormSettings = lazyScreen(async () => ({ default: (await import('./parts')).FormSettings }))

export default function Forms({ path }: ScreenProps) {
  const answer = match('/forms/answer/:token', path)
  const route = match('/forms/:id', path) ?? match('/forms/:id/:tab', path)
  if (answer) return <BackToForm token={answer.token} />
  if (route && /^\d+$/.test(route.id)) {
    const tab = route.tab === 'answers' || route.tab === 'settings' ? route.tab : 'questions'
    // A page of its own per form: another form's questions are never in
    // the editor of this one.
    return <AppFrame className="forms-frame"><FormPage key={route.id} id={Number(route.id)} tab={tab} /></AppFrame>
  }
  return <AppFrame className="forms-frame"><Home /></AppFrame>
}

// BackToForm: signed in now (the web app showed sign-in at this address
// first), back to the form's own page.
function BackToForm({ token }: { token: string }) {
  useEffect(() => {
    if (/^[A-Za-z0-9]{16,64}$/.test(token)) location.replace(`/p/f/${token}`)
  }, [token])
  return <Loading />
}

const when = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium' })
const count = new Intl.NumberFormat()

// stateOf is a form's state in a word, as its badge shows it.
function stateOf(f: Pick<Brief, 'state' | 'taking'>): { label: string; tone: 'neutral' | 'ok' | 'warn' } {
  if (f.taking) return { label: 'Open', tone: 'ok' }
  if (f.state === 'draft') return { label: 'Draft', tone: 'neutral' }
  if (f.state === 'open') return { label: 'Scheduled', tone: 'warn' }
  return { label: 'Closed', tone: 'neutral' }
}

// mark is a form's own colour, for its tile on Home: data, as a Deck
// board's colour, spread round the wheel so neighbours differ.
const mark = (id: number) => `hsl(${(id * 137) % 360} 55% 48%)`

// Home lists one's forms as cards, newest change first.
function Home() {
  const { data, error, reload } = useData(() => fapi.list(), [], 'forms:all')
  useUsable(data !== null || !!error)
  const [making, setMaking] = useState(false)
  const pages = useRows(data, (f) => f.title, 'Search forms')
  return (
    <Page title="Forms" action={<Button kind="primary" icon="plus" onClick={() => setMaking(true)}>New</Button>}>
      {error ? <NotNow error={error} retry={reload} /> : !data ? <Loading /> : data.length === 0 ? <Empty icon="forms" text="No forms" /> : (<>
        {pages.find}
        <ul className="forms-list" aria-label="Forms">
          {pages.rows.map((f) => {
            const st = stateOf(f)
            return (
              <li key={f.id}>
                <Link className="forms-item" href={formHref(f.id)} style={{ '--mark': mark(f.id) } as CSSProperties}>
                  <span className="forms-icon" aria-hidden><Icon name="forms" /></span>
                  <Badge tone={st.tone}>{st.label}</Badge>
                  <span className="forms-name">{f.title}</span>
                  <span className="forms-meta muted">{count.format(f.answers)} {f.answers === 1 ? 'answer' : 'answers'} · {when.format(new Date(f.modifiedAt))}</span>
                </Link>
              </li>
            )
          })}
        </ul>
        {pages.pager}
      </>)}
      <NewForm open={making} onClose={() => setMaking(false)} />
    </Page>
  )
}

function NewForm({ open, onClose }: { open: boolean; onClose: () => void }) {
  const [title, setTitle] = useState('')
  const make = useAction(async () => {
    const f = await fapi.create(title)
    navigate(formHref(f.id))
  })
  return (
    <Dialog open={open} title="New form" onClose={onClose}>
      <form className="stack" onSubmit={(e) => { e.preventDefault(); void make.run() }}>
        <Field label="Name" required maxLength={200} value={title} onChange={(e) => setTitle(e.target.value)} autoFocus />
        <ErrorText error={make.error} />
        <div className="actions"><Button kind="primary" type="submit" busy={make.busy}>Create</Button></div>
      </form>
    </Dialog>
  )
}

type Tab = 'questions' | 'answers' | 'settings'

// FormPage is one form: its bar (back, the title, the save status,
// Preview, Copy link, Open or Close) and the three tabs. The Questions
// and Settings tabs save by themselves and say how it went in the bar's
// one status.
function FormPage({ id, tab }: { id: number; tab: Tab }) {
  const { data: form, error, setData } = useData(() => fapi.get(id), [id])
  useUsable(form !== null || !!error)
  const [status, setStatus] = useState<SaveStatus>('saved')
  // Settings are saved whole, so each change is laid over the latest
  // saved settings, one request at a time: Open or Close in the bar and
  // a change in the Settings tab never send each other's old values.
  const latest = useRef(form)
  latest.current = form
  // A question's save and a setting's can cross on the way, each
  // carrying the other's part as it was: each takes only its own part.
  // keep takes a form saved by the Questions or Answers tab, with the
  // settings shown; putSettings below takes only the settings.
  const apply = useCallback((f: Form) => {
    latest.current = f
    setData(f)
  }, [setData])
  const keep = useCallback((f: Form) => {
    const cur = latest.current
    apply(cur ? { ...f, settings: cur.settings } : f)
  }, [apply])
  const queue = useRef<Promise<unknown>>(Promise.resolve())
  // The open tab's own way to save what waits, and the settings changed
  // and not saved yet, which outlive the tab.
  const flusher = useRef<() => Promise<unknown>>(async () => {})
  const waiting = useRef<Partial<Settings>>({})
  const putSettings = useCallback((p: Partial<Settings>, leaving = false) => {
    const send = async () => {
      // Over the settings as they are now, not as this page read them: a
      // form opened or closed elsewhere stays so. (No time to ask when
      // the page is going away.)
      const now = leaving ? latest.current! : await fapi.get(id)
      const s = { ...now.settings, ...p }
      const signedIn = s.audience !== 'anyone'
      const f = await fapi.settings(id, { ...s, oneEach: signedIn && s.oneEach, allowEdit: signedIn && s.allowEdit }, leaving)
      apply({ ...latest.current!, settings: f.settings, taking: f.taking })
      return f
    }
    const run = leaving ? send() : queue.current.then(send)
    queue.current = run.catch(() => {})
    return run
  }, [id, apply])
  const full = form?.level === 'full'
  const toggle = useAction(async () => {
    if (!form) return
    const open = !form.taking
    // Taking answers means now: a start still to come and an end already
    // past are taken away.
    const { closesAt } = form.settings
    const next = await putSettings(open ? { state: 'open', opensAt: undefined, closesAt: closesAt && new Date(closesAt) > new Date() ? closesAt : undefined } : { state: 'closed' })
    toast(next.taking ? 'Taking answers' : 'Closed')
  })
  if (error) return <NoAccess what="form" error={error} />
  if (!form) return <Page title="Form"><Loading /></Page>
  const copy = async () => {
    const ok = await navigator.clipboard?.writeText(form.address).then(() => true, () => false)
    toast(ok ? 'Link copied' : 'The link could not be copied')
  }
  const tabs: { id: Tab; label: string }[] = [
    { id: 'questions', label: 'Questions' }, { id: 'answers', label: `Answers (${count.format(form.answers)})` }, { id: 'settings', label: 'Settings' },
  ]
  const ended = !!form.settings.closesAt && new Date(form.settings.closesAt) <= new Date()
  const st = stateOf({ state: ended && form.settings.state === 'open' ? 'closed' : form.settings.state, taking: form.taking })
  const props = { form, onSaved: keep, onStatus: setStatus, putSettings, flusher, waiting }
  // Preview shows what was just typed: a change still waiting is saved
  // first (the window opens in the press, or the browser refuses it).
  const preview = (e: MouseEvent) => {
    if (status !== 'saving') return
    const w = window.open('', '_blank')
    if (!w) return
    e.preventDefault()
    w.opener = null
    void flusher.current().finally(() => { w.location.href = form.address })
  }
  return (
    <Page title={form.title} back={<BackButton parent="/forms" />}
      action={
        <>
          {tab !== 'answers' && form.level !== 'read' && (
            <span className="forms-status" role="status" aria-live="polite">{status === 'saved' ? 'Saved' : status === 'failed' ? 'Not saved' : 'Saving…'}</span>
          )}
          <Badge tone={st.tone}>{st.label}</Badge>
          <a className="btn btn-ghost forms-bar-wide" href={form.address} target="_blank" rel="noopener" aria-label="Preview" onClick={preview}><Icon name="eye" size={18} /><span>Preview</span></a>
          <IconButton icon="link" label="Copy link" onClick={() => void copy()} />
          {full && <Button kind={form.taking ? 'secondary' : 'primary'} busy={toggle.busy} onClick={() => void toggle.run()}>{form.taking ? 'Stop answers' : 'Take answers'}</Button>}
        </>
      }>
      <nav className="tabs forms-tabs" aria-label="Form">
        {tabs.map((t) => (
          <a key={t.id} href={formHref(id, t.id)} className={t.id === tab ? 'active' : ''} aria-current={t.id === tab ? 'page' : undefined}
            onClick={(e) => { e.preventDefault(); navigate(formHref(id, t.id), true) }}>{t.label}</a>
        ))}
      </nav>
      <ErrorText error={toggle.error} />
      {tab === 'questions' && <Editor {...props} />}
      {tab === 'answers' && <Suspense fallback={<Loading />}><Answers {...props} /></Suspense>}
      {tab === 'settings' && <Suspense fallback={<Loading />}><FormSettings {...props} /></Suspense>}
    </Page>
  )
}

// SaveStatus is what the bar says of the tab's saving: saved, a change
// waiting or on its way ("Saving…"), or refused ("Not saved", with the
// reason in the tab).
export type SaveStatus = 'saved' | 'saving' | 'failed'

export type FormProps = {
  form: Form; onSaved: (f: Form) => void; onStatus: (s: SaveStatus) => void
  putSettings: (p: Partial<Settings>, leaving?: boolean) => Promise<Form>
  flusher: RefObject<() => Promise<unknown>>; waiting: RefObject<Partial<Settings>>
}
