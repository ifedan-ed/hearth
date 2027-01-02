// The Settings tab: how the form takes answers, on cards that save by
// themselves as the Questions tab does (a moment after the last change,
// and on leaving the tab or the page; the status is in the form's bar):
// who may answer (and, for chosen people, the permissions dialog with
// its one role, Can answer), when it opens and closes, the most answers,
// one answer each, changing one's answer, the mail of each answer and the
// thank-you, and whether it is a quiz (and when people see their score);
// then deleting the form. Only those who manage the form's table change
// them. The link card has the form's QR code, drawn by the server, to
// download. Loaded with the tab, in the parts' chunk (parts.ts).
import { useCallback, useEffect, useRef, useState } from 'react'
import { navigate } from '../../lib/router'
import { PermissionsDialog } from '../../ui/perms'
import { Icon } from '../../ui/icons'
import { Copy } from '../../ui/copy'
import { ask, Button, ErrorText, Field, Switch, useAction } from '../../ui/ui'
import { fapi, type Settings } from './fapi'
import { noConnection, passing } from './useDraft'
import type { FormProps } from './Forms'

/** The form's address as a QR code, drawn by the server. */
const qrHref = (id: number, format: 'svg' | 'png', download = false) =>
  `/api/v1/forms/${id}/qr?format=${format}${download ? '&download=true' : ''}`

// local is an instant as a datetime-local field shows it, in the
// browser's zone; iso is the other way. The year always has four digits:
// one being typed passes through 0002, which the field shows only so.
const local = (v?: string) => {
  if (!v) return ''
  const d = new Date(v)
  const p = (n: number, to = 2) => String(n).padStart(to, '0')
  return `${p(d.getFullYear(), 4)}-${p(d.getMonth() + 1)}-${p(d.getDate())}T${p(d.getHours())}:${p(d.getMinutes())}`
}
const iso = (v: string) => (v ? new Date(v).toISOString() : undefined)

const audiences: { id: Settings['audience']; name: string }[] = [
  { id: 'anyone', name: 'Anyone with the link' },
  { id: 'signed_in', name: 'People signed in to Hearth' },
  { id: 'people', name: 'Only people I choose' },
]

const showScores: { id: NonNullable<Settings['showScore']>; name: string }[] = [
  { id: 'now', name: 'Right after sending' },
  { id: 'review', name: 'After I review the answers' },
  { id: 'never', name: 'Never' },
]

// The pause after the last change before it is saved, as the editor's.
const savePause = 800

type Patch = Partial<Settings>
const has = (p: Patch) => Object.keys(p).length > 0

export default function FormSettings({ form, onStatus, putSettings, flusher, waiting: pending }: FormProps) {
  const [people, setPeople] = useState(false)
  const full = form.level === 'full'
  // What was changed and is not saved yet, kept outside React's state so
  // a save that ends reads the latest: pending waits for the pause, sent
  // are on their way (in order). The cards show them over the saved
  // settings, so nothing typed is lost to a save landing.
  const sent = useRef<Patch[]>([])
  const last = useRef<Promise<boolean>>(Promise.resolve(true))
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const [shown, setShown] = useState<Patch>(pending.current)
  const [error, setError] = useState<unknown>(null)
  const show = useCallback(() => setShown(Object.assign({}, ...sent.current, pending.current)), [pending])
  const st = { ...form.settings, ...shown }
  const signedIn = st.audience !== 'anyone'

  const flush = useCallback(async (leaving = false) => {
    if (timer.current) clearTimeout(timer.current)
    timer.current = null
    const p = pending.current
    if (!has(p)) return true
    pending.current = {}
    sent.current.push(p)
    onStatus('saving')
    const run = putSettings(p, leaving)
    last.current = run.then(() => true, () => false)
    let ok = true
    try {
      await run
      setError(null)
    } catch (e) {
      // Refused (dates the wrong way round): kept to fix, under what was
      // changed after it, and sent again with the next change.
      const later: Patch = Object.assign({}, ...sent.current.slice(sent.current.indexOf(p) + 1), pending.current)
      for (const [k, v] of Object.entries(p)) if (!(k in later)) (pending.current as Record<string, unknown>)[k] = v
      setError(passing(e) ? noConnection : e)
      ok = false
      if (passing(e)) {
        if (timer.current) clearTimeout(timer.current)
        timer.current = setTimeout(() => void flush(), 5000)
      }
    }
    sent.current = sent.current.filter((x) => x !== p)
    show()
    if (!sent.current.length) onStatus(!ok ? 'failed' : has(pending.current) ? 'saving' : 'saved')
    return ok
  }, [onStatus, pending, putSettings, show])

  // set takes a change and saves it after a pause.
  const set = (p: Patch) => {
    pending.current = { ...pending.current, ...p }
    show()
    onStatus('saving')
    if (timer.current) clearTimeout(timer.current)
    timer.current = setTimeout(() => void flush(), savePause)
  }
  // Leaving the tab, the page or the app saves what waits.
  useEffect(() => {
    flusher.current = () => flush()
    // What another visit to this tab could not save.
    void flush()
    const away = () => { void flush(true) }
    const hidden = () => { if (document.visibilityState === 'hidden') away() }
    window.addEventListener('pagehide', away)
    document.addEventListener('visibilitychange', hidden)
    return () => {
      window.removeEventListener('pagehide', away)
      document.removeEventListener('visibilitychange', hidden)
      flusher.current = async () => {}
      void flush()
    }
  }, [flush, flusher])

  const remove = useAction(async () => {
    if (!(await ask(`Delete “${form.title}”? Its answers stay in its table in Tables.`, 'Delete'))) return
    await fapi.remove(form.id)
    // Nothing left to save on leaving.
    if (timer.current) clearTimeout(timer.current)
    pending.current = {}
    navigate('/forms', true)
  })
  // Choosing people needs the audience saved first: what waits is sent,
  // and the dialog opens once the last save has landed.
  const choose = async () => {
    if ((await flush()) && (await last.current)) setPeople(true)
  }
  return (
    <div className="stack forms-settings">
      <ErrorText error={error} />
      <section className="card" aria-label="Link" data-surface="card">
        <h2 className="section-title">Link</h2>
        <div className="stack">
          <Copy value={form.address} label="Link" />
          <div className="forms-qr">
            <img src={qrHref(form.id, 'svg')} alt={`QR code of the link to ${form.title}`} width={160} height={160} />
            <div className="forms-qr-actions">
              <a className="btn btn-secondary" href={qrHref(form.id, 'png', true)} download><Icon name="download" size={18} /><span>Download PNG</span></a>
              <a className="btn btn-secondary" href={qrHref(form.id, 'svg', true)} download><Icon name="download" size={18} /><span>Download SVG</span></a>
            </div>
          </div>
        </div>
      </section>
      <section className="card" data-surface="card"><fieldset className="stack forms-fieldset" disabled={!full}>
        <legend className="section-title">Who can answer</legend>
        {audiences.map((a) => (
          <label key={a.id} className="check-row">
            <input type="radio" name="audience" value={a.id} checked={st.audience === a.id} onChange={() => set({ audience: a.id })} /> {a.name}
          </label>
        ))}
        {st.audience === 'people' && (
          <div className="row">
            <Button type="button" icon="users" onClick={() => void choose()}>Choose people</Button>
          </div>
        )}
        <label className="check-row"><Switch checked={signedIn && !!st.oneEach} disabled={!signedIn} label="One answer each" onChange={(v) => set({ oneEach: v })} /> One answer each</label>
        <label className="check-row"><Switch checked={signedIn && !!st.allowEdit} disabled={!signedIn} label="People can change their answer" onChange={(v) => set({ allowEdit: v })} /> People can change their answer</label>
      </fieldset></section>
      <section className="card" data-surface="card"><fieldset className="stack forms-fieldset" disabled={!full}>
        <legend className="section-title">When</legend>
        <div className="forms-pair">
          <Field label="Opens" type="datetime-local" value={local(st.opensAt)} onChange={(e) => set({ opensAt: iso(e.target.value) })} />
          <Field label="Closes" type="datetime-local" value={local(st.closesAt)} onChange={(e) => set({ closesAt: iso(e.target.value) })} />
        </div>
        <Field label="Most answers" type="number" inputMode="numeric" min={0} max={1000000} placeholder="No limit" value={st.maxAnswers || ''}
          onChange={(e) => set({ maxAnswers: Math.max(0, Math.min(1000000, Number(e.target.value) || 0)) })} />
      </fieldset></section>
      <section className="card" data-surface="card"><fieldset className="stack forms-fieldset" disabled={!full}>
        <legend className="section-title">Quiz</legend>
        <label className="check-row"><Switch checked={!!st.quiz} label="This is a quiz" onChange={(v) => set({ quiz: v })} /> This is a quiz</label>
        {st.quiz && (
          <div className="field">
            <label htmlFor="form-show-score">Show each person their score</label>
            <select id="form-show-score" value={st.showScore || 'now'} onChange={(e) => set({ showScore: e.target.value as Settings['showScore'] })}>
              {showScores.map((x) => <option key={x.id} value={x.id}>{x.name}</option>)}
            </select>
          </div>
        )}
      </fieldset></section>
      <section className="card" data-surface="card"><fieldset className="stack forms-fieldset" disabled={!full}>
        <legend className="section-title">After an answer</legend>
        <div className="field">
          <label htmlFor="form-thanks">Thank-you message</label>
          <textarea id="form-thanks" rows={3} maxLength={2000} value={st.thanks ?? ''} placeholder="Your answer was sent." onChange={(e) => set({ thanks: e.target.value })} />
        </div>
        <label className="check-row"><Switch checked={!!st.notifyMail} label="Email me each answer" onChange={(v) => set({ notifyMail: v })} /> Email me each answer</label>
      </fieldset></section>
      <ErrorText error={remove.error} />
      {full && (
        <div className="row forms-save">
          <Button kind="danger" type="button" icon="trash" busy={remove.busy} onClick={() => void remove.run()}>Delete form</Button>
        </div>
      )}
      <PermissionsDialog open={people} onClose={() => setPeople(false)} title={form.title} roles={{ read: 'Can answer' }}
        load={async () => ({ inherits: false, grants: await fapi.people(form.id) })}
        save={async (_, grants, before) => ({ inherits: false, grants: await fapi.setPeople(form.id, grants, before) })} />
    </div>
  )
}
