// The Settings tab: how the form takes answers, one form on cards with
// Save at its foot (as Appointments' page settings): who may answer (and,
// for chosen people, the permissions dialog with its one role, Can
// answer), when it opens and closes, the most answers, one answer each,
// changing one's answer, the mail of each answer and the thank-you; then
// deleting the form. Only those who manage the form's table change them.
import { useEffect, useState, type FormEvent } from 'react'
import { navigate } from '../../lib/router'
import { PermissionsDialog } from '../../ui/perms'
import { ask, Button, Copy, ErrorText, Field, Switch, toast, useAction } from '../../ui/ui'
import { fapi, type Settings } from './fapi'
import type { FormProps } from './Forms'

// local is an instant as a datetime-local field shows it, in the
// browser's zone; iso is the other way.
function local(iso?: string): string {
  if (!iso) return ''
  const d = new Date(iso)
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}T${p(d.getHours())}:${p(d.getMinutes())}`
}
const iso = (v: string) => (v ? new Date(v).toISOString() : undefined)

const audiences: { id: Settings['audience']; name: string }[] = [
  { id: 'anyone', name: 'Anyone with the link' },
  { id: 'signed_in', name: 'People signed in to Hearth' },
  { id: 'people', name: 'Only people I choose' },
]

export function FormSettings({ form, onSaved }: FormProps) {
  const [st, setSt] = useState<Settings>(form.settings)
  const [people, setPeople] = useState(false)
  useEffect(() => setSt(form.settings), [form.settings])
  const full = form.level === 'full'
  const set = (p: Partial<Settings>) => setSt((x) => ({ ...x, ...p }))
  const signedIn = st.audience !== 'anyone'
  const save = useAction(async () => {
    const out = { ...st, oneEach: signedIn && st.oneEach, allowEdit: signedIn && st.allowEdit }
    onSaved(await fapi.settings(form.id, out))
    toast('Saved')
  })
  const remove = useAction(async () => {
    if (!(await ask(`Delete “${form.title}”? Its answers stay in its table in Tables.`, 'Delete'))) return
    await fapi.remove(form.id)
    navigate('/forms')
  })
  // Choosing people needs the audience saved first: it is, then the
  // dialog opens.
  const choose = async () => {
    if (form.settings.audience !== 'people' && !(await save.run())) return
    setPeople(true)
  }
  const submit = (e: FormEvent) => {
    e.preventDefault()
    void save.run()
  }
  const changed = JSON.stringify(st) !== JSON.stringify(form.settings)
  return (
    <form className="stack forms-settings" onSubmit={submit}>
      <section className="card stack" aria-label="Link" data-surface="card">
        <h2 className="section-title">Link</h2>
        <Copy value={form.address} label="Link" />
      </section>
      <fieldset className="card stack forms-fieldset" data-surface="card" disabled={!full}>
        <legend className="section-title">Who can answer</legend>
        {audiences.map((a) => (
          <label key={a.id} className="check-row forms-radio">
            <input type="radio" name="audience" value={a.id} checked={st.audience === a.id} onChange={() => set({ audience: a.id })} /> {a.name}
          </label>
        ))}
        {st.audience === 'people' && (
          <div className="actions forms-people">
            <Button type="button" icon="users" busy={save.busy} onClick={() => void choose()}>Choose people</Button>
          </div>
        )}
        <label className="check-row"><Switch checked={signedIn && !!st.oneEach} disabled={!signedIn} label="One answer each" onChange={(v) => set({ oneEach: v })} /> One answer each</label>
        <label className="check-row"><Switch checked={signedIn && !!st.allowEdit} disabled={!signedIn} label="People can change their answer" onChange={(v) => set({ allowEdit: v })} /> People can change their answer</label>
      </fieldset>
      <fieldset className="card stack forms-fieldset" data-surface="card" disabled={!full}>
        <legend className="section-title">When</legend>
        <div className="forms-pair">
          <Field label="Opens" type="datetime-local" value={local(st.opensAt)} onChange={(e) => set({ opensAt: iso(e.target.value) })} />
          <Field label="Closes" type="datetime-local" value={local(st.closesAt)} onChange={(e) => set({ closesAt: iso(e.target.value) })} />
        </div>
        <Field label="Most answers" type="number" inputMode="numeric" min={0} max={1000000} placeholder="No limit" value={st.maxAnswers || ''}
          onChange={(e) => set({ maxAnswers: Math.max(0, Math.min(1000000, Number(e.target.value) || 0)) })} />
      </fieldset>
      <fieldset className="card stack forms-fieldset" data-surface="card" disabled={!full}>
        <legend className="section-title">After an answer</legend>
        <div className="field">
          <label htmlFor="form-thanks">Thank-you message</label>
          <textarea id="form-thanks" rows={3} maxLength={2000} value={st.thanks ?? ''} placeholder="Your answer was sent." onChange={(e) => set({ thanks: e.target.value })} />
        </div>
        <label className="check-row"><Switch checked={!!st.notifyMail} label="Email me each answer" onChange={(v) => set({ notifyMail: v })} /> Email me each answer</label>
      </fieldset>
      <ErrorText error={save.error ?? remove.error} />
      {full && (
        <div className="actions forms-save">
          <Button kind="danger" type="button" icon="trash" busy={remove.busy} onClick={() => void remove.run()}>Delete form</Button>
          <span className="grow" />
          <Button kind="primary" type="submit" busy={save.busy} disabled={!changed}>Save</Button>
        </div>
      )}
      <PermissionsDialog open={people} onClose={() => setPeople(false)} title={form.title} roles={{ read: 'Can answer' }}
        load={async () => ({ inherits: false, grants: await fapi.people(form.id) })}
        save={async (_, grants) => ({ inherits: false, grants: await fapi.setPeople(form.id, grants) })} />
    </form>
  )
}
