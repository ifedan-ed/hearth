// Mail settings, in the mail screen's main pane: the mailboxes (add,
// sign in again, their colour and order, hide one or show it again,
// remove the additional ones; a mailbox of the organisation's assigned
// to the person is hidden, never removed), which invitations go into
// Calendar by themselves, desktop notifications, Hearth as the browser's
// mail handler, search by meaning with its progress, and per mailbox out
// of office and rules with blocked senders, where its server offers them
// (JMAP VacationResponse and Sieve).
//
//   /mail/settings              everything but the per-mailbox pages
//   /mail/settings/add          adding a mailbox
//   /mail/settings/:id/vacation out of office
//   /mail/settings/:id/rules    rules and blocked senders
//   /mail/settings/signatures   signatures (SignatureSettings.tsx, with the editor)
import { lazy, Suspense, useCallback, useEffect, useRef, useState, type FormEvent, type KeyboardEvent } from 'react'
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { useDismiss } from '../../lib/dismiss'
import { goBack, Link, match, navigate } from '../../lib/router'
import { useTitle } from '../../lib/title'
import { Icon } from '../../ui/icons'
import { ask, Button, Field, IconButton, Loading } from '../../ui/ui'
import { Waiting } from '../../ui/waiting'
import { moveAccount, POLICY_OFF, removeAccount, setAccountHidden } from './core/accounts'
import * as nc from './core/api'
import { applyToInbox, canFilter, canVacation, readFilters, saveFilters, saveVacation, type Vacation } from './core/filters'
import { describeIndex, refreshIndexStatus } from './core/indexStatus'
import { mailboxLabel, orderMailboxes } from './core/mailboxes'
import { canRegisterHandler, handlerRequested, registerHandler } from './core/mailto'
import { askPermission, notifications, setEnabled } from './core/notifications'
import type { Filters, Rule, RuleField } from './core/sieve'
import { account, errorText, ownMailboxes, state, type MailAccount } from './core/state'
import { showError, showSuccess } from './core/toast'
import { useMailVersion } from './core/reactive'
import type { Layout } from './Mail'
import { AddAccount } from './AddAccount'
import { AccountDot } from './parts'
import { COLOUR_NAMES, COLOURS, colourVar, type Colour } from './core/colours'
import { FONTS, SIZES } from './core/formats'

// The signature page brings the composer's editor: loaded when it opens.
const SignatureSettings = lazy(() => import('./SignatureSettings'))

export default function Settings({ path, layout }: { path: string, layout: Layout }) {
  let m
  useTitle('Mail settings')
  const head = (title: string, back = '/mail/settings') => (
    <div className="mail-settings-head">
      <IconButton icon="back" label="Back" onClick={() => goBack(back)} />
      <h1>{title}</h1>
    </div>
  )
  let body
  if (path === '/mail/settings/add') {
    body = <>{head('Add a mailbox')}<section className="mail-settings-section"><AddAccount onDone={() => navigate('/mail')} /></section></>
  } else if (path === '/mail/settings/signatures') {
    body = <>{head('Signatures')}<Suspense fallback={<Loading />}><SignatureSettings /></Suspense></>
  } else if ((m = match('/mail/settings/:id/vacation', path)) && account(m.id)) {
    body = <>{head(titled('Out of office', m.id))}<VacationPanel acct={m.id} /></>
  } else if ((m = match('/mail/settings/:id/rules', path)) && account(m.id)) {
    body = <>{head(titled('Rules', m.id))}<RulesPanel acct={m.id} /></>
  } else {
    body = <>{head('Mail settings', '/mail')}<Main /></>
  }
  return <div className={`mail-settings mail-settings-${layout}`}><div className="mail-settings-column">{body}</div></div>
}

function titled(what: string, acct: string) {
  return state.accounts.length > 1 ? `${what} · ${account(acct)?.username ?? ''}` : what
}

function Main() {
  const [status, setStatus] = useState<nc.SemanticStatus | null>(null)
  const [busy, setBusy] = useState(false)
  const [asked, setAsked] = useState(handlerRequested())
  const load = async () => {
    if (!state.semanticAvailable) return
    try {
      const s = await nc.semanticStatus()
      setStatus(s)
      state.semanticEnabled = s.enabled
    } catch (e) {
      showError(nc.messageOf(e))
    }
  }
  useEffect(() => {
    void load()
    // While the page is open, show indexing progress as it happens.
    const t = setInterval(() => { if (state.semanticEnabled) void load() }, 4000)
    return () => clearInterval(t)
  }, [])
  const toggleMeaning = async () => {
    setBusy(true)
    try {
      const s = await nc.setSemantic(!state.semanticEnabled)
      setStatus(s)
      state.semanticEnabled = s.enabled
      void refreshIndexStatus()
    } catch (e) {
      showError(nc.messageOf(e))
    } finally {
      setBusy(false)
    }
  }
  const remove = async (a: MailAccount) => {
    if (!(await ask(`${a.username} is disconnected from Hearth. Its mail stays on its server.`, 'Remove mailbox'))) return
    try {
      await removeAccount(a.id)
      showSuccess(`${a.username} removed`)
    } catch (e) {
      showError(errorText(e))
    }
  }
  const act = async (what: () => Promise<void>) => {
    try {
      await what()
    } catch (e) {
      showError(errorText(e))
    }
  }
  // The mailboxes the person can order: all but the native one, which
  // stays first.
  const movable = ownMailboxes().filter((a) => !a.native)
  // Where an administrator forwards them: shown, not theirs to change.
  const forwards = useData(() => api<Schemas['MailForwardsOutputBody']>('GET', '/mail/forwards'))
  const forwardOf = (id: string) => forwards.data?.forwards?.find((f) => String(f.account) === id)
  const byAccount = new Map((status?.status?.accounts ?? []).map((s) => [String(s.account), s]))
  return (
    <>
      <section className="mail-settings-section" aria-labelledby="mail-set-accounts">
        <h2 id="mail-set-accounts">Mailboxes</h2>
        <ul className="mail-set-list">
          {/* The person's own: a group mailbox is the mail server's and its admin's, nothing here is set for it. */}
          {ownMailboxes().map((a) => (
            <li key={a.id} className="mail-set-row">
              <ColourPicker a={a} />
              <span className="mail-set-text">
                <span className="mail-set-name">{a.username}</span>
                <span className="muted">{a.needsSignIn ? 'Signed out' : a.error === POLICY_OFF ? 'Switched off by your organisation' : a.error ? 'Not reachable' : a.native || a.owned ? 'Hearth' : a.kind === 'imap' ? `IMAP · ${a.server}` : a.server.replace(/^https?:\/\//, '')}</span>
                {forwardOf(a.id) && <span className="muted">{`Your administrator forwards it to ${forwardOf(a.id)!.to}${forwardOf(a.id)!.keepCopy ? '' : ', no copy stays here'}`}</span>}
              </span>
              {a.needsSignIn && !a.owned && (a.auth === 'oauth' && a.provider
                ? <a className="btn" href={nc.connectUrl({ address: a.username, provider: a.provider })}>Sign in</a>
                : <Link className="btn" href="/mail/settings/add">Sign in</Link>)}
              {a.connected && canVacation(a.id) && <Link className="btn btn-ghost" href={`/mail/settings/${a.id}/vacation`}>Out of office</Link>}
              {a.connected && canFilter(a.id) && <Link className="btn btn-ghost" href={`/mail/settings/${a.id}/rules`}>Rules</Link>}
              {movable.length > 1 && !a.native && (
                <>
                  <IconButton icon="arrowUp" label={`Move ${a.username} up`} disabled={movable[0] === a} onClick={() => void act(() => moveAccount(a.id, -1))} />
                  <IconButton icon="arrowDown" label={`Move ${a.username} down`} disabled={movable[movable.length - 1] === a} onClick={() => void act(() => moveAccount(a.id, 1))} />
                </>
              )}
              {!a.native && <IconButton icon="eyeOff" label={`Hide ${a.username}`} onClick={() => void act(() => setAccountHidden(a.id, true))} />}
              {/* The native mailbox and one assigned by an admin are the admin's to remove. */}
              {!a.native && !a.owned && <IconButton icon="trash" label={`Remove ${a.username}`} onClick={() => void remove(a)} />}
            </li>
          ))}
          {state.hidden.map((a) => (
            <li key={a.id} className="mail-set-row mail-set-hidden">
              <span className="mail-set-text">
                <span className="mail-set-name">{a.username}</span>
                <span className="muted">Hidden</span>
              </span>
              <Button onClick={() => void act(() => setAccountHidden(a.id, false))}>Show</Button>
            </li>
          ))}
        </ul>
        <div><Link className="btn" href="/mail/settings/add"><Icon name="plus" size={18} /><span>Add a mailbox</span></Link></div>
      </section>

      <section className="mail-settings-section" aria-labelledby="mail-set-writing">
        <h2 id="mail-set-writing">Writing</h2>
        <div className="mail-set-row">
          <span className="mail-set-text"><span className="mail-set-name">Signatures</span></span>
          <Link className="btn" href="/mail/settings/signatures">Edit</Link>
        </div>
        <ComposeFont />
      </section>

      <section className="mail-settings-section" aria-labelledby="mail-set-invites">
        <h2 id="mail-set-invites">Invitations</h2>
        <InvitationsSetting />
      </section>

      <SaveRulesSetting />

      <section className="mail-settings-section" aria-labelledby="mail-set-notes">
        <h2 id="mail-set-notes">Notifications</h2>
        <div className="mail-set-row">
          <span className="mail-set-text"><span className="mail-set-name">Desktop notifications</span>
            {notifications.permission === 'denied' && <span className="muted">Blocked in this browser</span>}</span>
          {notifications.enabled && notifications.permission === 'default' && <Button onClick={() => void askPermission()}>Allow</Button>}
          <button type="button" role="switch" className="switch" aria-checked={notifications.enabled && notifications.permission === 'granted'} aria-label="Desktop notifications"
            disabled={!notifications.supported || notifications.permission === 'denied'} onClick={() => void setEnabled(!(notifications.enabled && notifications.permission === 'granted'))}><span /></button>
        </div>
      </section>

      {canRegisterHandler() && (
        <section className="mail-settings-section" aria-labelledby="mail-set-links">
          <h2 id="mail-set-links">Email links</h2>
          <div className="mail-set-row">
            <span className="mail-set-text"><span className="mail-set-name">Open email links in Hearth</span>{asked && <span className="muted">Asked</span>}</span>
            {/* Offered once: the browser keeps the answer in its own settings. */}
            {!asked && <Button onClick={() => { registerHandler(location.origin); setAsked(true) }}>Use Hearth</Button>}
          </div>
        </section>
      )}

      {state.semanticAvailable && (
        <section className="mail-settings-section" aria-labelledby="mail-set-meaning">
          <h2 id="mail-set-meaning">Search by meaning</h2>
          <div className="mail-set-row">
            <span className="mail-set-text"><span className="mail-set-name">Find mail by what it is about</span></span>
            <button type="button" role="switch" className="switch" aria-checked={state.semanticEnabled} aria-label="Search by meaning" disabled={busy} onClick={() => void toggleMeaning()}><span /></button>
          </div>
          {state.semanticEnabled && (
            <ul className="mail-set-list">
              {status?.error && <li className="error-text">{status.error}</li>}
              {ownMailboxes().map((a) => {
                const s = byAccount.get(a.id)
                const d = s ? describeIndex(s, status?.status?.error ?? null) : null
                return (
                  <li key={a.id} className="mail-set-row">
                    <AccountDot colour={a.colour} />
                    <span className="mail-set-text"><span className="mail-set-name">{a.username}</span><span className="muted">{d ? d.detail : 'Waiting'}</span></span>
                    <span className={`mail-index-label ${d?.tone ?? 'working'}`}>{d?.label ?? 'Indexing'}</span>
                  </li>
                )
              })}
            </ul>
          )}
        </section>
      )}
    </>
  )
}

/**
 * The senders whose attachments are saved into a folder as they arrive
 * (made from a message's Save all), each removable. Shown only when there
 * are some: a rule is made where the attachments are, not here.
 */
function SaveRulesSetting() {
  const [rules, setRules] = useState<nc.SaveRule[] | null>(null)
  const [busy, setBusy] = useState(0)
  useEffect(() => { nc.saveRules().then(setRules, () => setRules(null)) }, [])
  if (!rules?.length) return null
  const remove = async (r: nc.SaveRule) => {
    setBusy(r.id)
    try {
      await nc.deleteSaveRule(r.id)
      setRules((list) => list?.filter((x) => x.id !== r.id) ?? null)
      showSuccess(`${r.sender}: attachments no longer saved`)
    } catch (e) {
      showError(errorText(e))
    } finally {
      setBusy(0)
    }
  }
  const box = (id: number) => state.accounts.find((a) => a.id === String(id))?.username
  return (
    <section className="mail-settings-section" aria-labelledby="mail-set-saves">
      <h2 id="mail-set-saves">Saving attachments</h2>
      <ul className="mail-set-list">
        {rules.map((r) => (
          <li key={r.id} className="mail-set-row">
            <span className="mail-set-text"><span className="mail-set-name">{r.sender}</span>
              <span className="muted">{r.folder ? `To ${r.folder === '/' ? 'Files' : r.folder}` : 'Folder gone'}{box(r.account) && ownMailboxes().length > 1 ? ` · ${box(r.account)}` : ''}</span></span>
            <IconButton icon="trash" label={`Stop saving from ${r.sender}`} disabled={busy === r.id} onClick={() => void remove(r)} />
          </li>
        ))}
      </ul>
    </section>
  )
}

/** Which invitations arriving by mail go into Calendar by themselves (unanswered), saved as soon as one is picked. */
function InvitationsSetting() {
  const [value, setValue] = useState<nc.Invitations | null>(null)
  useEffect(() => { nc.invitations().then(setValue, () => setValue(null)) }, [])
  const save = async (next: nc.Invitations) => {
    const before = value
    setValue(next)
    try {
      await nc.setInvitations(next)
    } catch (e) {
      setValue(before)
      showError(errorText(e))
    }
  }
  return (
    <div className="mail-set-row">
      <span className="mail-set-text"><span className="mail-set-name">Add invitations to my calendar</span></span>
      <select aria-label="Add invitations to my calendar" value={value ?? 'known'} disabled={value === null} onChange={(e) => void save(e.target.value as nc.Invitations)}>
        <option value="known">From people I know</option>
        <option value="always">Always</option>
        <option value="never">Never</option>
      </select>
    </div>
  )
}

/** The font and size new mail is written in, saved as soon as one is picked. */
function ComposeFont() {
  useMailVersion()
  const save = async (font: string, size: number) => {
    const before = { font: state.composeFont, size: state.composeSize }
    state.composeFont = font
    state.composeSize = size
    try {
      await nc.setComposeFont(font, size)
    } catch (e) {
      state.composeFont = before.font
      state.composeSize = before.size
      showError(errorText(e))
    }
  }
  return (
    <div className="mail-set-row mail-font-row">
      <span className="mail-set-text"><span className="mail-set-name">Font</span></span>
      <select aria-label="Default font" value={state.composeFont} onChange={(e) => void save(e.target.value, state.composeSize)}>
        {FONTS.map((f) => <option key={f.key} value={f.key}>{f.label}</option>)}
      </select>
      <select aria-label="Default size" value={state.composeSize} onChange={(e) => void save(state.composeFont, Number(e.target.value))}>
        {SIZES.map((n) => <option key={n} value={n}>{n} pt</option>)}
      </select>
    </div>
  )
}

/**
 * A mailbox's colour: its dot as a button, opening the colours to pick
 * from (a menu of radio items, so arrow keys and screen readers know it).
 * Saved at once; the other tabs hear of it through mail.accounts.
 */
function ColourPicker({ a }: { a: MailAccount }) {
  const [open, setOpen] = useState(false)
  const menu = useRef<HTMLDivElement>(null)
  const button = useRef<HTMLButtonElement>(null)
  const close = useCallback(() => setOpen(false), [])
  useDismiss(open, close, menu, button)
  useEffect(() => {
    if (open) menu.current?.querySelector<HTMLElement>('[aria-checked="true"]')?.focus()
  }, [open])
  const choose = async (c: string) => {
    setOpen(false)
    button.current?.focus()
    const before = a.colour
    a.colour = c
    try {
      a.colour = (await nc.setAccountColour(a.id, c)).colour
    } catch (e) {
      a.colour = before
      showError(errorText(e))
    }
  }
  // Arrows move between the colours, as in any menu.
  const keys = (e: KeyboardEvent<HTMLDivElement>) => {
    const items = [...(menu.current?.querySelectorAll<HTMLElement>('[role="menuitemradio"]') ?? [])]
    const i = items.indexOf(document.activeElement as HTMLElement)
    const step = { ArrowRight: 1, ArrowDown: 1, ArrowLeft: -1, ArrowUp: -1 }[e.key]
    if (step) {
      e.preventDefault()
      items[(i + step + items.length) % items.length]?.focus()
    } else if (e.key === 'Escape') {
      setOpen(false)
      button.current?.focus()
    }
  }
  return (
    <span className="mail-colour">
      <button ref={button} type="button" className="icon-btn" aria-label={`Colour of ${a.username}: ${COLOUR_NAMES[a.colour as Colour] ?? a.colour}`}
        aria-haspopup="menu" aria-expanded={open} onClick={() => setOpen(!open)}>
        <AccountDot colour={a.colour} />
      </button>
      {open && (
        <div ref={menu} className="mail-colour-menu" role="menu" aria-label={`Colour of ${a.username}`} data-surface="menu" onKeyDown={keys}>
          {COLOURS.map((c) => (
            <button key={c} type="button" role="menuitemradio" aria-checked={c === a.colour} aria-label={COLOUR_NAMES[c]} title={COLOUR_NAMES[c]}
              tabIndex={c === a.colour ? 0 : -1} className="mail-colour-swatch" style={{ background: colourVar(c) }} onClick={() => void choose(c)}>
              {c === a.colour && <Icon name="check" size={16} />}
            </button>
          ))}
        </div>
      )}
    </span>
  )
}

/** A YYYY-MM-DD date in the viewer's zone, from a UTC date-time. */
const day = (iso: string | null) => {
  if (!iso) return ''
  const d = new Date(iso)
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`
}
/** The start of a local day as UTC; the last day runs to its end. */
const startOf = (ymd: string, plusDays = 0) => {
  const [y, m, d] = ymd.split('-').map(Number)
  return new Date(y, m - 1, d + plusDays).toISOString().replace(/\.\d{3}Z$/, 'Z')
}

function VacationPanel({ acct }: { acct: string }) {
  const [form, setForm] = useState<{ on: boolean, first: string, last: string, subject: string, text: string } | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  useEffect(() => {
    readFilters(acct).then(({ vacation: v }) => setForm({
      on: !!v?.isEnabled, first: day(v?.fromDate ?? null),
      // toDate is the first moment after the absence.
      last: v?.toDate ? day(new Date(new Date(v.toDate).getTime() - 1000).toISOString()) : '',
      subject: v?.subject ?? '', text: v?.textBody ?? '',
    }), (e) => setError(errorText(e)))
  }, [acct])
  if (!form) return error ? <p className="error-text">{error}</p> : <Loading />
  const save = async (e: FormEvent) => {
    e.preventDefault()
    if (form.first && form.last && form.last < form.first) {
      setError('The last day is before the first.')
      return
    }
    setBusy(true)
    setError('')
    try {
      const v: Vacation = { isEnabled: form.on, fromDate: form.first ? startOf(form.first) : null, toDate: form.last ? startOf(form.last, 1) : null,
        subject: form.subject.trim() || null, textBody: form.text }
      await saveVacation(acct, v)
      showSuccess(form.on ? 'Out of office is on' : 'Out of office is off')
      navigate('/mail/settings', true)
    } catch (err) {
      setError(errorText(err))
    } finally {
      setBusy(false)
    }
  }
  return (
    <form className="mail-settings-section stack" onSubmit={save}>
      <div className="mail-set-row">
        <span className="mail-set-text"><span className="mail-set-name">Out of office</span></span>
        <button type="button" role="switch" className="switch" aria-checked={form.on} aria-label="Out of office" onClick={() => setForm({ ...form, on: !form.on })}><span /></button>
      </div>
      <div className="field-pair">
        <Field label="First day" type="date" value={form.first} onChange={(e) => setForm({ ...form, first: e.target.value })} />
        <Field label="Last day" type="date" value={form.last} min={form.first || undefined} onChange={(e) => setForm({ ...form, last: e.target.value })} />
      </div>
      <Field label="Subject" placeholder="Out of office" value={form.subject} onChange={(e) => setForm({ ...form, subject: e.target.value })} />
      <div className="field"><label htmlFor="mail-vacation-text">Message</label>
        <textarea id="mail-vacation-text" rows={6} value={form.text} onChange={(e) => setForm({ ...form, text: e.target.value })} />
      </div>
      {error && <p className="error-text" role="alert">{error}</p>}
      <div className="actions">
        <Button kind="ghost" type="button" onClick={() => navigate('/mail/settings', true)}>Cancel</Button>
        <Button kind="primary" type="submit" busy={busy} disabled={form.on && !form.text.trim()}>Save</Button>
      </div>
    </form>
  )
}

const FIELDS: { value: RuleField, label: string }[] = [
  { value: 'from', label: 'From' }, { value: 'to', label: 'To or Cc' }, { value: 'subject', label: 'Subject' }, { value: 'list', label: 'Mailing list' },
]

/** The filters less this rule, found by what it says: its place may have changed in another tab. */
function without(f: Filters, r: Rule): Filters {
  const says = (x: Rule) => JSON.stringify([x.field, x.value, x.folderId, x.markRead])
  const at = f.rules.findIndex((x) => says(x) === says(r))
  return { ...f, rules: f.rules.filter((_, j) => j !== at) }
}

function RulesPanel({ acct }: { acct: string }) {
  const [filters, setFilters] = useState<Filters | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [busy, setBusy] = useState(false)
  const [form, setForm] = useState({ field: 'from' as RuleField, value: '', folderId: '', markRead: false, existing: true })
  const folders = orderMailboxes(account(acct)?.mailboxes ?? []).filter(({ mailbox }) => !['drafts', 'sent', 'scheduled', 'snoozed'].includes(mailbox.role ?? ''))
  const load = useCallback(() => readFilters(acct).then((r) => { setFilters(r.filters); setError(null) }, setError), [acct])
  useEffect(() => void load(), [load])
  if (!filters) return <Waiting error={error} retry={load} />
  const change = async (fn: (f: Filters) => Filters, done: string) => {
    setBusy(true)
    setError(null)
    try {
      await saveFilters(acct, fn)
      setFilters((await readFilters(acct)).filters)
      showSuccess(done)
      return true
    } catch (e) {
      showError(errorText(e))
      return false
    } finally {
      setBusy(false)
    }
  }
  const add = async (e: FormEvent) => {
    e.preventDefault()
    const folder = folders.find(({ mailbox }) => mailbox.id === form.folderId)?.mailbox
    if (!folder || !form.value.trim()) return
    const rule: Rule = { field: form.field, value: form.value.trim(), folderId: folder.id, folderName: folder.name, markRead: form.markRead }
    if (!(await change((f) => ({ ...f, rules: [...f.rules, rule] }), 'Rule added'))) return
    if (form.existing) {
      const moved = await applyToInbox(acct, rule).catch(() => 0)
      if (moved) showSuccess(`${moved} moved to ${mailboxLabel(folder)}`)
    }
    setForm({ ...form, value: '' })
  }
  const folderName = (r: Rule) => {
    const mb = account(acct)?.mailboxes.find((x) => x.id === r.folderId)
    return mb ? mailboxLabel(mb) : r.folderName
  }
  return (
    <>
      <section className="mail-settings-section" aria-labelledby="mail-rules">
        <h2 id="mail-rules">Rules</h2>
        {filters.rules.length === 0 ? <p className="muted">No rules</p> : (
          <ul className="mail-set-list">
            {filters.rules.map((r, i) => (
              <li key={i} className="mail-set-row">
                <span className="mail-set-text"><span className="mail-set-name">{FIELDS.find((f) => f.value === r.field)?.label} contains “{r.value}”</span>
                  <span className="muted">Move to {folderName(r)}{r.markRead ? ', mark read' : ''}</span></span>
                <IconButton icon="trash" label="Remove rule" disabled={busy} onClick={() => void change((f) => without(f, r), 'Rule removed')} />
              </li>
            ))}
          </ul>
        )}
        <form className="mail-rule-form" onSubmit={add}>
          <select aria-label="When" value={form.field} onChange={(e) => setForm({ ...form, field: e.target.value as RuleField })}>
            {FIELDS.map((f) => <option key={f.value} value={f.value}>{f.label}</option>)}
          </select>
          <input aria-label="Contains" placeholder="contains" value={form.value} onChange={(e) => setForm({ ...form, value: e.target.value })} />
          <select aria-label="Move to" value={form.folderId} required onChange={(e) => setForm({ ...form, folderId: e.target.value })}>
            <option value="" disabled>Move to</option>
            {folders.map(({ mailbox, depth }) => <option key={mailbox.id} value={mailbox.id}>{' '.repeat(depth)}{mailboxLabel(mailbox)}</option>)}
          </select>
          <label className="mail-check"><input type="checkbox" checked={form.markRead} onChange={(e) => setForm({ ...form, markRead: e.target.checked })} /> Mark read</label>
          <label className="mail-check"><input type="checkbox" checked={form.existing} onChange={(e) => setForm({ ...form, existing: e.target.checked })} /> Also the Inbox now</label>
          <Button kind="primary" type="submit" busy={busy} disabled={!form.value.trim() || !form.folderId}>Add rule</Button>
        </form>
      </section>
      <section className="mail-settings-section" aria-labelledby="mail-blocked">
        <h2 id="mail-blocked">Blocked senders</h2>
        {filters.blocked.length === 0 ? <p className="muted">Nobody blocked</p> : (
          <ul className="mail-set-list">
            {filters.blocked.map((b) => (
              <li key={b} className="mail-set-row">
                <span className="mail-set-text"><span className="mail-set-name">{b}</span></span>
                <Button kind="ghost" disabled={busy} onClick={() => void change((f) => ({ ...f, blocked: f.blocked.filter((x) => x !== b) }), `${b} unblocked`)}>Unblock</Button>
              </li>
            ))}
          </ul>
        )}
      </section>
    </>
  )
}
