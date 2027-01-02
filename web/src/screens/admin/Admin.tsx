// Admin sections: accounts, groups, team folders, jobs and the audit log.
// Only shown to admins (the API refuses everyone else anyway).
import { useEffect, useState, type FormEvent } from 'react'
import { api, type Schemas, type User } from '../../api/client'
import { useData } from '../../lib/data'
import type { ScreenProps } from '../../shell/modules'
import { ago, device, when } from '../../lib/format'
import { useUsable } from '../../lib/usable'
import { Icon, type IconName } from '../../ui/icons'
import { usePages, useRows } from '../../ui/find'
import { RowMenu } from '../../ui/rowmenu'
import { SettingRow, SettingsGroup } from '../../shell/Sections'
import { Copy } from '../../ui/copy'
import { ask, Avatar, Badge, Button, Dialog, Empty, ErrorText, Field, IconButton, Switch, toast, useAction } from '../../ui/ui'
import { Waiting } from '../../ui/waiting'
import { ExportDialog, KeepDialog, Reads, VerifyDialog } from './Reads'
import '../settings/settings.css'
import '../../ui/shared.css'
import { allUsers } from './allUsers'
import { ConnectedServers } from './ConnectedServers'
import { Moderation } from './Moderation'

// Each section is registered by its module (screens/admin/sections.ts,
// modules/files.ts) and drawn by the shared admin screen
// (shell/Sections.tsx), which loads this file when one is first opened.

// UsersSection is the Users section with the signed-in admin.
export function UsersSection({ boot }: ScreenProps) {
  return <Users me={boot.user!} />
}

// randomPassword makes a strong password for a new account or a reset:
// 18 characters from an alphabet without look-alikes.
function randomPassword() {
  const abc = 'abcdefghjkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789'
  const bytes = crypto.getRandomValues(new Uint8Array(18))
  return Array.from(bytes, (b) => abc[b % abc.length]).join('')
}

function Users({ me }: { me: User }) {
  const pages = usePages('Search users')
  const { data, error, reload } = useData(() => api<Schemas['UsersListOutputBody']>('GET', `/admin/users?${pages.query}`), [pages.query], `admin:users:${pages.query}`)
  const groups = useData(() => api<Schemas['GroupsOutputBody']>('GET', '/admin/groups'), [], 'admin:groups')
  // Accounts people asked for themselves that wait for an admin
  // (Administration, Sign-in: Creating accounts, Needs approval).
  const waiting = useData(() => api<Schemas['WaitingSignupsOutputBody']>('GET', '/admin/signups'), [], 'admin:signups')
  const answer = useAction(async (fn: () => Promise<void>) => { await fn(); await waiting.reload(); await reload() })
  const [creating, setCreating] = useState(false)
  const [adding, setAdding] = useState(false)
  const [open, setOpen] = useState<User | null>(null)
  useUsable(data !== null)
  const list = data?.users ?? []
  return (
    <div className="stack">
      <div className="toolbar">
        {pages.find}
        <Button icon="mail" onClick={() => setAdding(true)}>Add by email</Button>
        <Button kind="primary" icon="plus" onClick={() => setCreating(true)}>New user</Button>
      </div>
      {(waiting.data?.signups ?? []).length > 0 && (
        <section className="stack" aria-label="Waiting for approval">
          <h2 className="section-title">Waiting for approval</h2>
          <ErrorText error={answer.error} />
          <ul className="list">
            {waiting.data!.signups.map((w) => (
              <li key={w.id}>
                <span className="list-main">
                  <Avatar name={w.displayName || w.username} />
                  <span className="list-text">
                    <span className="list-title">{w.displayName || w.username}</span>
                    <span className="muted">{w.username} · {w.email}{w.passkey ? ' · Passkey' : ''}{w.plan ? ` · ${w.plan}` : ''}</span>
                  </span>
                </span>
                <span className="actions">
                  <Button disabled={answer.busy} onClick={() => void answer.run(async () => { await api('DELETE', `/admin/signups/${w.id}`); toast('Declined') })}>Decline</Button>
                  <Button kind="primary" disabled={answer.busy} onClick={() => void answer.run(async () => { await api('POST', `/admin/signups/${w.id}/approve`); toast('Approved') })}>Approve</Button>
                </span>
              </li>
            ))}
          </ul>
        </section>
      )}
      {data && <DefaultQuota value={data.defaultQuota} onSaved={() => void reload()} />}
      {data === null ? <Waiting error={error} retry={reload} /> : list.length === 0 ? <Empty icon="user" text="No users" /> : (
        <ul className="list">
          {list.map((u) => (
            <li key={u.id}>
              <button className="list-main" onClick={() => setOpen(u)}>
                <Avatar name={u.displayName || u.username} />
                <span className="list-text">
                  <span className="list-title">{u.displayName || u.username}</span>
                  <span className="muted">{u.username}{u.email ? ` · ${u.email}` : ''}</span>
                </span>
              </button>
              <span className="badges">
                {u.isAdmin && <Badge tone="accent">Admin</Badge>}
                {u.kind === 'guest' && <Badge>Guest</Badge>}
                {u.deletedAt ? <Badge tone="warn">Deleted</Badge> : u.disabled && <Badge tone="warn">Disabled</Badge>}
                {u.twoFactor && <Badge tone="ok">2FA</Badge>}
              </span>
              {u.kind !== 'guest' && u.effectiveQuota && u.effectiveQuota.source !== 'none' && (
                <span className="muted list-meta">{quotaText(u.effectiveQuota)}</span>
              )}
              <span className="muted list-meta hide-phone">{u.lastLoginAt ? ago(u.lastLoginAt) : 'Never signed in'}</span>
            </li>
          ))}
        </ul>
      )}
      {pages.pager(data?.users?.length, data?.total)}
      <CreateUser open={creating} groups={groups.data?.groups ?? []} onClose={() => setCreating(false)} onCreated={() => { void reload(); void groups.reload() }} />
      <AddByEmail open={adding} groups={groups.data?.groups ?? []} onClose={() => setAdding(false)} onAdded={() => { void reload(); void groups.reload() }} />
      <UserDialog user={open} me={me} groups={groups.data?.groups ?? []} onClose={() => setOpen(null)} onChanged={(u) => { setOpen((o) => (!u || o?.id === u.id ? u : o)); void reload(); void groups.reload() }} />
    </div>
  )
}

function CreateUser({ open, groups, onClose, onCreated }: { open: boolean; groups: Schemas['GroupInfo'][]; onClose: () => void; onCreated: () => void }) {
  const blank = { username: '', email: '', displayName: '', password: '', kind: 'user', isAdmin: false, groupIds: [] as number[] }
  const [f, setF] = useState(blank)
  const [made, setMade] = useState<{ username: string; password: string } | null>(null)
  // Every change below goes through the latest form (setF with a
  // function): a field typed into before the opening's password was
  // rendered kept a form without it, and the password field came up
  // empty (admin.spec, "admin manages users and groups").
  useEffect(() => {
    if (open) setF({ ...blank, password: randomPassword() })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open])
  const save = useAction(async () => {
    await api('POST', '/admin/users', { ...f, isAdmin: f.kind === 'guest' ? false : f.isAdmin })
    setMade({ username: f.username, password: f.password })
    onCreated()
  })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    void save.run()
  }
  const close = () => {
    setMade(null)
    save.setError(null)
    onClose()
  }
  return (
    <Dialog open={open} title={made ? 'User created' : 'New user'} onClose={close}>
      {made ? (
        <div className="stack">
          <Copy value={made.username} label="Username" />
          <Copy value={made.password} label="Password" />
          <div className="actions"><Button kind="primary" onClick={close}>Done</Button></div>
        </div>
      ) : (
        <form className="stack" onSubmit={submit}>
          <Field label="Username" required maxLength={64} pattern="[A-Za-z0-9][A-Za-z0-9._@\-]*" autoCapitalize="none" spellCheck={false}
            value={f.username} onChange={(e) => setF((x) => ({ ...x, username: e.target.value }))} autoFocus />
          <Field label="Display name" maxLength={128} value={f.displayName} onChange={(e) => setF((x) => ({ ...x, displayName: e.target.value }))} />
          <Field label="Email" type="email" maxLength={254} value={f.email} onChange={(e) => setF((x) => ({ ...x, email: e.target.value }))} />
          <div className="field-row">
            <Field label="Password" className="grow" required minLength={8} value={f.password} onChange={(e) => setF((x) => ({ ...x, password: e.target.value }))} autoComplete="off" spellCheck={false} />
            <IconButton icon="key" label="New password" type="button" onClick={() => setF((x) => ({ ...x, password: randomPassword() }))} />
          </div>
          <fieldset className="choice">
            <legend>Account</legend>
            {[['user', 'Member'], ['guest', 'Guest']].map(([k, label]) => (
              <label key={k}><input type="radio" name="kind" checked={f.kind === k} onChange={() => setF((x) => ({ ...x, kind: k }))} />{label}</label>
            ))}
            {f.kind === 'user' && <label><input type="checkbox" checked={f.isAdmin} onChange={(e) => setF((x) => ({ ...x, isAdmin: e.target.checked }))} />Admin</label>}
          </fieldset>
          {groups.length > 0 && <GroupPicker groups={groups} value={f.groupIds} onChange={(groupIds) => setF((x) => ({ ...x, groupIds }))} />}
          <ErrorText error={save.error} />
          <div className="actions"><Button kind="primary" type="submit" busy={save.busy}>Create</Button></div>
        </form>
      )}
    </Dialog>
  )
}

// What became of an address in Add by email.
const addedWords: Record<string, string> = { added: 'Added', exists: 'Has an account', invalid: 'Not an address', mail_failed: 'Added, mail not sent' }

// AddByEmail adds people by address alone: each gets an account with no
// password and a mailed link to set one (internal/users byemail.go).
// One or many addresses, separated by commas, spaces or new lines.
function AddByEmail({ open, groups, onClose, onAdded }: { open: boolean; groups: Schemas['GroupInfo'][]; onClose: () => void; onAdded: () => void }) {
  const [text, setText] = useState('')
  const [groupIds, setGroupIds] = useState<number[]>([])
  const [results, setResults] = useState<Schemas['Added'][] | null>(null)
  const save = useAction(async () => {
    const emails = text.split(/[\s,;]+/).filter(Boolean)
    const r = await api<Schemas['AddByEmailOutputBody']>('POST', '/admin/users/by-email', { emails, groupIds })
    setResults(r.results)
    onAdded()
  })
  const close = () => {
    setText('')
    setGroupIds([])
    setResults(null)
    save.setError(null)
    onClose()
  }
  return (
    <Dialog open={open} title={results ? 'Added by email' : 'Add by email'} onClose={close}>
      {results ? (
        <div className="stack">
          <ul className="list">
            {results.map((r) => (
              <li key={r.email}>
                <span className="list-text grow">
                  <span className="list-title">{r.email}</span>
                  {r.username && <span className="muted">{r.username}</span>}
                </span>
                <Badge tone={r.status === 'added' ? 'ok' : r.status === 'exists' ? undefined : 'warn'}>{addedWords[r.status] ?? r.status}</Badge>
              </li>
            ))}
          </ul>
          <div className="actions"><Button kind="primary" onClick={close}>Done</Button></div>
        </div>
      ) : (
        <form className="stack" onSubmit={(e) => { e.preventDefault(); void save.run() }}>
          <div className="field">
            <label htmlFor="add-by-email">Email addresses</label>
            <textarea id="add-by-email" rows={5} required autoFocus autoCapitalize="none" spellCheck={false} value={text} onChange={(e) => setText(e.target.value)} />
          </div>
          {groups.length > 0 && <GroupPicker groups={groups} value={groupIds} onChange={setGroupIds} />}
          <ErrorText error={save.error} />
          <div className="actions"><Button kind="primary" type="submit" busy={save.busy}>Add</Button></div>
        </form>
      )}
    </Dialog>
  )
}

function UserDialog({ user, me, groups, onClose, onChanged }: { user: User | null; me: User; groups: Schemas['GroupInfo'][]; onClose: () => void; onChanged: (u: User | null) => void }) {
  const [reset, setReset] = useState<string | null>(null)
  const act = useAction(async (fn: () => Promise<void>) => fn())
  useEffect(() => {
    setReset(null)
    act.setError(null)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [user?.id])
  if (!user) return <Dialog open={false} title="" onClose={onClose}>{null}</Dialog>
  const patch = (body: object) => act.run(async () => onChanged(await api<User>('PATCH', `/admin/users/${user.id}`, body)))
  const self = user.id === me.id
  return (
    <Dialog open title={user.displayName || user.username} onClose={onClose} wide>
      <div className="stack">
        <div className="user-head">
          <Avatar name={user.displayName || user.username} size={44} />
          <div>
            <div className="list-title">{user.username}</div>
            <div className="muted">{user.email || 'No email'} · {user.lastLoginAt ? `Signed in ${ago(user.lastLoginAt).toLowerCase()}` : 'Never signed in'}</div>
          </div>
        </div>
        <ErrorText error={act.error} />
        {user.deletedAt ? (
          <div className="setting">
            <span>Deleted {when(user.deletedAt)}</span>
            <Button onClick={() => patch({ disabled: false })}>Undo</Button>
          </div>
        ) : (
          <div className="setting">
            <span>Disabled</span>
            <Switch checked={user.disabled} label="Disabled" disabled={self} onChange={(v) => patch({ disabled: v })} />
          </div>
        )}
        {user.kind === 'guest' && user.email && !user.disabled && (
          <div className="setting">
            <span>Guest</span>
            <Button busy={act.busy} onClick={() => act.run(async () => {
              const r = await api<Schemas['MadeMemberOutputBody']>('POST', `/admin/users/${user.id}/member`)
              onChanged(r.user)
              toast(r.mailFailed ? 'Now a member. The mail could not be sent.' : 'Now a member. Link sent.')
            })}>Make member</Button>
          </div>
        )}
        {user.kind !== 'guest' && (
          <div className="setting">
            <span>Admin</span>
            <Switch checked={user.isAdmin} label="Admin" onChange={(v) => patch({ isAdmin: v })} />
          </div>
        )}
        {groups.length > 0 && (
          <GroupPicker groups={groups} value={user.groups.map((g) => g.id)} disabled={act.busy} onChange={(ids) => patch({ groupIds: ids })} />
        )}
        <QuotaSetting user={user} onSave={(quota) => patch({ quota })} />
        {user.kind !== 'guest' && (
          <OwnLimit key={user.id} label="Longest meeting" own={user.meetingLimit} inherited={user.inheritedMeetingLimit} unit="min" per={1} text={(n) => `${n} min`}
            onSave={(meetingLimit) => patch({ meetingLimit })} />
        )}
        {user.plan && (
          <div className="setting">
            <span>Plan</span>
            <span className="field-value">{user.plan}</span>
          </div>
        )}
        <div className="setting setting-block">
          <div className="setting-row">
            <span>Password</span>
            <span className="actions">
              {user.kind !== 'guest' && user.email && !user.disabled && (
                <Button onClick={() => void act.run(async () => { await api('POST', `/admin/users/${user.id}/password-link`); toast('Link sent') })}>Mail a link</Button>
              )}
              <Button onClick={() => setReset(randomPassword())}>Reset</Button>
            </span>
          </div>
          {reset !== null && (
            <form className="stack" onSubmit={(e) => { e.preventDefault(); void act.run(async () => { await api('POST', `/admin/users/${user.id}/password`, { password: reset }); toast('Password set'); }) }}>
              <Copy value={reset} label="New password" />
              <div className="actions"><Button kind="primary" type="submit" busy={act.busy}>Set password</Button></div>
            </form>
          )}
        </div>
        {user.twoFactor && (
          <div className="setting">
            <span>Two-factor</span>
            <Button onClick={() => act.run(async () => {
              if (!(await ask(`Remove ${user.username}'s authenticator app, passkeys and backup codes?`, 'Reset two-factor'))) return
              await api('POST', `/admin/users/${user.id}/reset-two-factor`)
              onChanged(await api<User>('GET', `/admin/users/${user.id}`))
            })}>Reset</Button>
          </div>
        )}
        <div className="setting">
          <span>Sign-in waits</span>
          <Button onClick={() => act.run(async () => {
            await api('POST', `/admin/users/${user.id}/clear-signin-waits`)
            toast('Sign-in waits cleared')
          })}>Clear</Button>
        </div>
        {!self && (
          <div className="setting">
            <span>Devices</span>
            <Button onClick={() => act.run(async () => {
              if (!(await ask(`Sign ${user.username} out everywhere and wipe Hearth from their apps?`, 'Wipe devices'))) return
              const w = await api<Schemas['Wiped']>('POST', `/admin/users/${user.id}/wipe`)
              toast(w.apps ? `Wiped: ${w.apps} ${w.apps === 1 ? 'app' : 'apps'} told to delete Hearth's data` : 'Signed out everywhere')
            })}>Wipe</Button>
          </div>
        )}
        {!self && !user.deletedAt && (
          <div className="danger-zone">
            <Button kind="danger" icon="trash" onClick={() => act.run(async () => {
              if (!(await ask(`Delete ${user.username} and everything theirs?`, 'Delete user'))) return
              // Under a retention policy the account waits, disabled, until
              // its kept days pass (users.Delete): it stays in the list.
              const d = await api<Schemas['Deletion'] | undefined>('DELETE', `/admin/users/${user.id}`)
              if (d?.keptUntil) {
                toast(`Kept until ${when(d.keptUntil)}`)
                onChanged(await api<User>('GET', `/admin/users/${user.id}`))
                return
              }
              toast('User deleted')
              onChanged(null)
            })}>Delete user</Button>
          </div>
        )}
      </div>
    </Dialog>
  )
}

export function Groups() {
  const { data, error, reload } = useData(() => api<Schemas['GroupsOutputBody']>('GET', '/admin/groups'), [], 'admin:groups')
  const [name, setName] = useState('')
  const [open, setOpen] = useState<Schemas['GroupInfo'] | null>(null)
  const create = useAction(async () => {
    await api('POST', '/admin/groups', { name })
    setName('')
    await reload()
  })
  useUsable(data !== null)
  const list = useRows(data?.groups, (g) => g.name, 'Search groups')
  return (
    <div className="stack">
      <form className="inline-form" onSubmit={(e) => { e.preventDefault(); void create.run() }}>
        <Field label="Group name" required maxLength={64} value={name} onChange={(e) => setName(e.target.value)} />
        <Button kind="primary" icon="plus" type="submit" busy={create.busy}>Create</Button>
      </form>
      <ErrorText error={create.error} />
      {list.find}
      {data === null ? <Waiting error={error} retry={reload} /> : (data.groups ?? []).length === 0 ? <Empty icon="users" text="No groups" /> : (
        <ul className="list">
          {list.rows.map((g) => (
            <li key={g.id}>
              <button className="list-main" onClick={() => setOpen(g)}>
                <span className="list-icon"><Icon name="users" /></span>
                <span className="list-text">
                  <span className="list-title">{g.name}</span>
                  {g.quota >= 0 && <span className="muted">{formatBytes(g.quota)}</span>}
                </span>
              </button>
              <span className="muted list-meta">{g.members}</span>
            </li>
          ))}
        </ul>
      )}
      {list.pager}
      <GroupDialog key={open?.id} group={open} onClose={() => setOpen(null)} onChanged={() => { setOpen(null); void reload() }} />
    </div>
  )
}

function GroupDialog({ group, onClose, onChanged }: { group: Schemas['GroupInfo'] | null; onClose: () => void; onChanged: () => void }) {
  const [name, setName] = useState('')
  const members = useData(async () => (group ? api<Schemas['GroupMembersOutputBody']>('GET', `/admin/groups/${group.id}/members`) : null), [group?.id])
  const act = useAction(async (fn: () => Promise<void>) => fn())
  const list = useRows(members.data?.members, (p) => `${p.displayName} ${p.username}`, 'Search members', { own: true })
  useEffect(() => setName(group?.name ?? ''), [group])
  if (!group) return <Dialog open={false} title="" onClose={onClose}>{null}</Dialog>
  return (
    <Dialog open title={group.name} onClose={onClose}>
      <div className="stack">
        <form className="inline-form" onSubmit={(e) => { e.preventDefault(); void act.run(async () => { await api('PATCH', `/admin/groups/${group.id}`, { name }); onChanged() }) }}>
          <Field label="Name" required maxLength={64} value={name} onChange={(e) => setName(e.target.value)} />
          <Button type="submit">Rename</Button>
        </form>
        <GroupLimit label="Quota (GB)" path={`/admin/groups/${group.id}/quota`} field="quota" value={group.quota} per={GB} onSaved={onChanged} />
        <GroupLimit label="Longest meeting (minutes)" path={`/admin/groups/${group.id}/meeting-limit`} field="minutes" value={group.meetingLimit} per={1} onSaved={onChanged} />
        <ErrorText error={act.error} />
        {members.data && ((members.data.members ?? []).length === 0 ? <p className="muted">No members</p> : (
          <>{list.find}<ul className="list compact">
            {list.rows.map((p) => (
              <li key={p.id}>
                <span className="list-main"><Avatar name={p.displayName || p.username} size={28} /><span className="list-text"><span className="list-title">{p.displayName || p.username}</span><span className="muted">{p.username}</span></span></span>
                <span className="muted hide-phone">Group admin</span>
                <Switch label={`Group admin: ${p.displayName || p.username}`} checked={p.admin} onChange={(admin) => void act.run(async () => { await api('PUT', `/admin/groups/${group.id}/admins/${p.id}`, { admin }); await members.reload() })} />
              </li>
            ))}
          </ul>{list.pager}</>
        ))}
        <div className="danger-zone">
          <Button kind="danger" icon="trash" onClick={() => act.run(async () => {
            if (!(await ask(`Delete the group ${group.name}?`, 'Delete group'))) return
            await api('DELETE', `/admin/groups/${group.id}`)
            onChanged()
          })}>Delete group</Button>
        </div>
      </div>
    </Dialog>
  )
}

const filters = [
  { value: '', title: 'All' },
  { value: 'signin.', title: 'Sign-ins' },
  { value: 'security.', title: 'Security' },
  { value: 'admin.', title: 'Admin' },
  // The audit of reads (O6): a list of its own, not a prefix.
  { value: 'reads', title: 'Reads' },
]

// actionText writes an audit action as words: "admin.user_created" is
// "User created".
// The sign-in group's names say little without the group ("signin.ok"
// read as "Ok"); the others read as they are ("App password created").
const SIGNIN_WORDS: Record<string, string> = {
  'signin.ok': 'Signed in', 'signin.failed': 'Sign-in failed', 'signin.throttled': 'Sign-in held back (too many tries)',
  'signin.signout': 'Signed out', 'signin.second_factor_failed': 'Second factor failed',
  'signin.sso_logout': 'Signed out by the organisation', 'identity.linked': 'Linked to the organisation',
  'identity.account_created': 'Account made at first sign-in', 'identity.disabled_by_provider': 'Disabled by the organisation',
  'identity.enabled_by_provider': 'Enabled by the organisation', 'admin.sso_changed': 'Organisation sign-in changed', 'admin.meeting_settings_changed': 'Meeting service changed', 'admin.meeting_settings_removed': 'Meeting service removed', 'admin.app_turned_off': 'App turned off', 'admin.app_turned_on': 'App turned on', 'admin.kerberos_changed': 'Kerberos sign-in changed',
  'identity.kerberos_linked': 'Linked to Kerberos', 'identity.kerberos_unlinked': 'Unlinked from Kerberos',
  'admin.mail_provisioning_changed': 'Mailboxes changed',
  'admin.user_deletion_kept': 'User deleted, kept for the retention days',
  'admin.user_signin_waits_cleared': 'Sign-in waits cleared',
  'signin.app_allowed': 'App allowed to sign in', 'signin.app_from_browser': 'App signed in through the browser',
  'signin.app_password_not_here': 'App password refused for a mailbox or use it does not open',
}

function actionText(a: string) {
  if (SIGNIN_WORDS[a]) return SIGNIN_WORDS[a]
  const s = a.slice(a.indexOf('.') + 1).replace(/_/g, ' ')
  return s[0].toUpperCase() + s.slice(1)
}

export function Audit() {
  const [prefix, setPrefix] = useState('')
  const [dialog, setDialog] = useState<'export' | 'keep' | 'verify' | null>(null)
  const reads = prefix === 'reads'
  const pages = usePages(reads ? 'Search reads' : 'Search the log')
  const { data, error, reload } = useData(async () => (reads ? null : api<Schemas['AuditOutputBody']>('GET', `/admin/audit?prefix=${prefix}&${pages.query}`)), [prefix, pages.query])
  const entries = data?.entries ?? null
  useUsable(reads || entries !== null)
  const show = (value: string) => { setPrefix(value); pages.go(1, true) }
  return (
    <div className="stack">
      <div className="toolbar">
        {pages.find}
        <IconButton icon="certificate" label="Verify" onClick={() => setDialog('verify')} />
        <IconButton icon="download" label="Export" onClick={() => setDialog('export')} />
        <IconButton icon="tune" label="Keep entries" onClick={() => setDialog('keep')} />
      </div>
      <div className="segmented" role="tablist" aria-label="Filter">
        {filters.map((f) => <button key={f.value} role="tab" aria-selected={prefix === f.value} onClick={() => show(f.value)}>{f.title}</button>)}
      </div>
      <ExportDialog open={dialog === 'export'} onClose={() => setDialog(null)} />
      <KeepDialog open={dialog === 'keep'} onClose={() => setDialog(null)} />
      <VerifyDialog open={dialog === 'verify'} onClose={() => setDialog(null)} />
      {reads ? <Reads pages={pages} /> : entries === null ? <Waiting error={error} retry={reload} /> : entries.length === 0 ? <Empty icon="list" text={pages.words ? 'Nothing found' : 'Nothing yet'} /> : (
        <ul className="list audit">
          {entries.map((e) => (
            <li key={e.id}>
              <span className="list-main"><span className="list-text">
                <span className="list-title">{actionText(e.action)}{e.targetName && <span className="muted"> · {e.targetName}</span>}</span>
                <span className="muted">{e.actorName || 'Someone'} · {e.ip || 'no address'} · {device(e.userAgent)}</span>
              </span></span>
              <time className="muted list-meta" dateTime={e.at} title={when(e.at)}>{ago(e.at)}</time>
            </li>
          ))}
        </ul>
      )}
      {!reads && pages.pager(entries?.length, data?.total)}
    </div>
  )
}

// Sizes are typed and shown in GB (decimal, as disks are sold).
const GB = 1_000_000_000

export function formatBytes(n: number): string {
  if (n < 0) return 'No limit'
  if (n < 1000) return `${n} B`
  const units = ['KB', 'MB', 'GB', 'TB']
  let v = n / 1000
  let i = 0
  while (v >= 1000 && i < units.length - 1) {
    v /= 1000
    i++
  }
  return `${v < 10 ? v.toFixed(1).replace(/\.0$/, '') : Math.round(v)} ${units[i]}`
}

// amountOrNone reads a limit typed in units of per; empty is no limit.
function amountOrNone(text: string, per: number): number {
  const t = text.trim()
  if (!t) return -1
  const n = Number(t.replace(',', '.'))
  return Number.isFinite(n) && n >= 0 ? Math.round(n * per) : NaN
}

// gbOrNone reads a quota typed in GB.
const gbOrNone = (text: string) => amountOrNone(text, GB)

// quotaText says a storage quota that applies and where it comes from,
// for the Users list: "20 GB · group Staff", "10 GB · default".
function quotaText(q: Schemas['EffectiveQuota']): string {
  const from = q.source === 'group' ? `group ${q.group}` : q.source
  return `${formatBytes(q.limit)} · ${from}`
}

// inheritedText names what applies to a person without a limit of their
// own: their largest group's, the default or none.
function inheritedText(q: Schemas['EffectiveQuota'] | undefined, say: (n: number) => string): string {
  if (!q || q.source === 'none') return 'No limit'
  return q.source === 'group' ? `Group ${q.group}: ${say(q.limit)}` : `Default: ${say(q.limit)}`
}

// A person's own quota or meeting limit as the API says it
// (internal/quota): bytes or minutes, or one of these.
const OWN_NONE = -1
const OWN_NO_LIMIT = -2

// OwnLimit is a person's own quota or meeting limit: what they inherit
// (their largest group's or the default), one of their own, or their own
// No limit (offered only when they would inherit a limit). Their own
// always wins.
function OwnLimit({ label, note, own, inherited, unit, per, text: say, onSave }: {
  label: string; note?: string; own: number; inherited?: Schemas['EffectiveQuota']
  unit: string; per: number; text: (n: number) => string; onSave: (own: number) => void
}) {
  const start = own === OWN_NONE ? 'inherit' : own === OWN_NO_LIMIT ? 'nolimit' : 'own'
  const shown = own >= 0 ? String(own / per) : ''
  const [mode, setMode] = useState(start)
  const [text, setText] = useState(shown)
  useEffect(() => {
    setMode(start)
    setText(shown)
  }, [start, shown])
  const typed = text.trim() === '' ? NaN : amountOrNone(text, per)
  const value = mode === 'inherit' ? OWN_NONE : mode === 'nolimit' ? OWN_NO_LIMIT : typed
  return (
    <form className="setting" onSubmit={(e) => { e.preventDefault(); if (!Number.isNaN(value)) onSave(value) }}>
      <span>{label} <span className="muted">{note}</span></span>
      <span className="row quota-row">
        <select aria-label={label} value={mode} onChange={(e) => setMode(e.target.value)}>
          <option value="inherit">{inheritedText(inherited, say)}</option>
          <option value="own">Own</option>
          {(mode === 'nolimit' || (inherited && inherited.limit >= 0)) && <option value="nolimit">No limit</option>}
        </select>
        {mode === 'own' && (
          <span className="setting-amount">
            <input inputMode="decimal" aria-label={`${label} in ${unit}`} value={text} onChange={(e) => setText(e.target.value)}
              aria-invalid={Number.isNaN(typed) || undefined} autoFocus={start !== 'own'} />
            <span className="muted">{unit}</span>
          </span>
        )}
        <Button type="submit" disabled={Number.isNaN(value) || value === own}>Save</Button>
      </span>
    </form>
  )
}

// QuotaSetting is a person's storage quota.
function QuotaSetting({ user, onSave }: { user: User; onSave: (quota: number) => void }) {
  const usage = useData(() => api<Schemas['UsageOutputBody']>('GET', `/admin/users/${user.id}/usage`), [user.id])
  return <OwnLimit key={user.id} label="Quota" note={usage.data ? formatBytes(usage.data.used) + ' used' : ''} own={user.quota} inherited={user.inheritedQuota}
    unit="GB" per={GB} text={formatBytes} onSave={onSave} />
}

// DefaultQuota is the quota of everyone with none of their own and no
// group's, at the top of Users. Empty is none.
function DefaultQuota({ value, onSaved }: { value: number; onSaved: () => void }) {
  const [text, setText] = useState(value < 0 ? '' : String(value / GB))
  useEffect(() => setText(value < 0 ? '' : String(value / GB)), [value])
  const bytes = gbOrNone(text)
  const save = useAction(async () => {
    await api('PUT', '/admin/default-quota', { quota: bytes })
    toast('Saved')
    onSaved()
  })
  return (
    <>
      <form className="setting" onSubmit={(e) => { e.preventDefault(); if (!Number.isNaN(bytes)) void save.run() }}>
        <span className="setting-label"><strong>Default quota</strong></span>
        <span className="row">
          <span className="setting-amount">
            <input inputMode="decimal" aria-label="Default quota in GB" placeholder="No limit" value={text}
              onChange={(e) => setText(e.target.value)} aria-invalid={Number.isNaN(bytes) || undefined} />
            <span className="muted">GB</span>
          </span>
          {bytes !== value && <Button type="submit" busy={save.busy} disabled={Number.isNaN(bytes)}>Save</Button>}
        </span>
      </form>
      <ErrorText error={save.error} />
    </>
  )
}

// GroupLimit is a group's storage quota or longest meeting in its dialog,
// typed in units of per. Empty is none.
function GroupLimit({ label, path, field, value, per, onSaved }: { label: string; path: string; field: string; value: number; per: number; onSaved: () => void }) {
  const shown = value < 0 ? '' : String(value / per)
  const [text, setText] = useState(shown)
  useEffect(() => setText(shown), [shown])
  const typed = amountOrNone(text, per)
  const save = useAction(async () => {
    await api('PUT', path, { [field]: typed })
    toast('Saved')
    onSaved()
  })
  return (
    <>
      <form className="inline-form" onSubmit={(e) => { e.preventDefault(); if (!Number.isNaN(typed)) void save.run() }}>
        <Field label={label} inputMode="decimal" placeholder="None" value={text} onChange={(e) => setText(e.target.value)}
          aria-invalid={Number.isNaN(typed) || undefined} />
        <Button type="submit" busy={save.busy} disabled={Number.isNaN(typed) || typed === value}>Save</Button>
      </form>
      <ErrorText error={save.error} />
    </>
  )
}

// Spaces (sharing step S5): every space, its managers, its libraries'
// size and quota. Team folders became spaces, so this replaced the Team
// folders page. A space opens to its quotas, Add manager (for a space
// whose managers have gone; a team folder's space starts with none) and,
// for a space that is no team's, Delete. Below the list: comment
// moderation and the comments held for review (Moderation.tsx).
export function Spaces() {
  const { data, error, reload } = useData(() => api<Schemas['AdminSpacesOutputBody']>('GET', '/admin/spaces'), [], 'admin:spaces')
  const [open, setOpen] = useState<Schemas['AdminSpace'] | null>(null)
  useUsable(data !== null)
  const list = useRows(data?.spaces, (x) => `${x.title} ${x.managers.join(' ')}`, 'Search spaces')
  const used = (s: Schemas['AdminSpace']) => s.libraries.reduce((n, l) => n + l.used, 0)
  return (
    <div className="stack">
      {list.find}
      {data === null ? <Waiting error={error} retry={reload} /> : (data.spaces ?? []).length === 0 ? <Empty icon="spaces" text="No spaces" /> : (
        <ul className="list" aria-label="Spaces">
          {list.rows.map((s) => (
            <li key={s.id}>
              <button className="list-main" onClick={() => setOpen(s)}>
                <span className="list-icon"><Icon name={s.teamName ? 'users' : 'spaces'} /></span>
                <span className="list-text">
                  <span className="list-title">{s.title}</span>
                  <span className="muted">{s.managers.join(', ') || 'No managers'}</span>
                </span>
              </button>
              <span className="muted list-meta">{formatBytes(used(s))}</span>
            </li>
          ))}
        </ul>
      )}
      {list.pager}
      <SpaceDialog space={open} onClose={() => setOpen(null)} onSaved={(close) => { if (close) setOpen(null); void reload() }} />
      <Moderation />
    </div>
  )
}

function SpaceDialog({ space, onClose, onSaved }: { space: Schemas['AdminSpace'] | null; onClose: () => void; onSaved: (close: boolean) => void }) {
  const [quotas, setQuotas] = useState<Record<number, string>>({})
  const [pick, setPick] = useState('')
  const people = useData(async () => (space ? allUsers() : null), [space?.id])
  useEffect(() => {
    setQuotas(Object.fromEntries((space?.libraries ?? []).map((l) => [l.id, l.quota >= 0 ? String(l.quota / GB) : ''])))
    setPick('')
  }, [space])
  const save = useAction(async () => {
    for (const l of space?.libraries ?? []) {
      const q = gbOrNone(quotas[l.id] ?? '')
      if (q !== l.quota) await api('PUT', `/admin/libraries/${l.id}/quota`, { quota: q })
    }
    toast('Saved')
    onSaved(true)
  })
  const manager = useAction(async () => {
    await api('POST', `/admin/spaces/${space!.id}/managers`, { userId: Number(pick) })
    setPick('')
    toast('Manager added')
    onSaved(true)
  })
  const del = useAction(async () => {
    if (!space || !(await ask(`Delete ${space.title} and everything in it?`, 'Delete space'))) return
    await api('DELETE', `/admin/spaces/${space.id}`)
    onSaved(true)
  })
  const members = (people.data ?? []).filter((u) => u.kind !== 'guest')
  const bad = (space?.libraries ?? []).some((l) => Number.isNaN(gbOrNone(quotas[l.id] ?? '')))
  return (
    <Dialog open={space !== null} title={space?.title ?? ''} onClose={onClose}>
      <form className="stack" onSubmit={(e) => { e.preventDefault(); void save.run() }}>
        {(space?.libraries ?? []).map((l) => (
          <Field key={l.id} label={`${l.title}: ${formatBytes(l.used)} used, quota in GB`} inputMode="decimal" placeholder="No limit"
            value={quotas[l.id] ?? ''} onChange={(e) => setQuotas({ ...quotas, [l.id]: e.target.value })} />
        ))}
        <div className="field">
          <label htmlFor="space-manager">Add manager</label>
          <div className="row">
            <select id="space-manager" value={pick} onChange={(e) => setPick(e.target.value)}>
              <option value="">Choose a member</option>
              {members.map((u) => <option key={u.id} value={u.id}>{u.displayName || u.username}</option>)}
            </select>
            <Button type="button" icon="plus" disabled={!pick} busy={manager.busy} onClick={() => void manager.run()}>Add</Button>
          </div>
        </div>
        <ErrorText error={save.error || manager.error || del.error || people.error} />
        <div className="actions">
          {space && !space.teamName && <Button kind="danger" type="button" icon="trash" onClick={() => void del.run()}>Delete</Button>}
          <span className="grow" />
          <Button kind="primary" type="submit" busy={save.busy} disabled={bad}>Save</Button>
        </div>
      </form>
    </Dialog>
  )
}

const jobStates = [
  { value: '', title: 'All' },
  { value: 'pending', title: 'Waiting' },
  { value: 'running', title: 'Running' },
  { value: 'failed', title: 'Failed' },
  { value: 'done', title: 'Done' },
]

// Lanes are background work (Photos' stages): each lane's jobs at once of
// its width, how many wait, and why its backlog waits when it does.
function Lanes({ lanes, load }: { lanes: Schemas['LaneState'][]; load?: Schemas['JobLoad'] }) {
  return (
    <section aria-label="Background work">
      <h2 className="section-title">Background work</h2>
      {load && <p className="muted">Server: memory {Math.round(load.memory)} %, processors {Math.round(load.cpu)} %</p>}
      <ul className="list audit">
        {lanes.map((l) => (
          <li key={l.name}>
            <span className="list-main"><span className="list-text">
              <span className="list-title">{l.name}</span>
              <span className="muted">
                {l.running} of {l.width} running · {l.waiting.toLocaleString()} waiting{l.failed ? ` · ${l.failed} failed` : ''}
                {l.rate >= 0 ? ` · ${l.rate} a minute` : ''}
              </span>
            </span></span>
            <Badge tone={l.held ? 'warn' : l.running ? 'accent' : 'neutral'}>{l.held ? `Paused: ${l.held}` : l.running ? 'Working' : 'Idle'}</Badge>
          </li>
        ))}
      </ul>
    </section>
  )
}

export function Jobs() {
  const [state, setState] = useState('')
  const pages = usePages('Search jobs')
  const { data, error, reload } = useData(() => api<Schemas['JobsOutputBody']>('GET', `/admin/jobs?state=${state}&${pages.query}`), [state, pages.query], `admin:jobs:${state}:${pages.query}`)
  const act = useAction(async (fn: () => Promise<unknown>) => { await fn(); await reload() })
  useUsable(data !== null)
  const tone = (s: string) => (s === 'failed' ? 'warn' : s === 'done' ? 'ok' : s === 'running' ? 'accent' : 'neutral') as 'warn' | 'ok' | 'accent' | 'neutral'
  return (
    <div className="stack">
      <div className="segmented" role="tablist" aria-label="State">
        {jobStates.map((s) => (
          <button key={s.value} role="tab" aria-selected={state === s.value} onClick={() => { setState(s.value); pages.go(1, true) }}>
            {s.title}{s.value && data ? ` ${data.counts[s.value] ?? 0}` : ''}
          </button>
        ))}
      </div>
      {pages.find}
      <ErrorText error={act.error} />
      {data && data.lanes.length > 0 && <Lanes lanes={data.lanes} load={data.load} />}
      {data === null ? <Waiting error={error} retry={reload} /> : data.jobs.length === 0 ? <Empty icon="list" text="No jobs" /> : (
        <ul className="list audit">
          {data.jobs.map((j) => (
            <li key={j.id}>
              <span className="list-main"><span className="list-text">
                <span className="list-title">{j.kind}{j.key && j.key !== 'recurring' ? <span className="muted"> · {j.key}</span> : ''}</span>
                <span className="muted">
                  {j.state === 'pending' || j.state === 'running' ? `Due ${when(j.runAt)}` : `Finished ${j.finishedAt ? ago(j.finishedAt) : ''}`}
                  {j.attempts > 0 ? ` · attempt ${j.attempts} of ${j.maxAttempts}` : ''}
                </span>
                {j.lastError && <span className="job-error">{j.lastError}</span>}
              </span></span>
              <Badge tone={tone(j.state)}>{j.state === 'pending' ? 'Waiting' : j.state[0].toUpperCase() + j.state.slice(1)}</Badge>
              {j.state === 'failed' && <Button kind="ghost" onClick={() => act.run(() => api('POST', `/admin/jobs/${j.id}/retry`))}>Retry</Button>}
              {j.state !== 'running' && <IconButton icon="trash" label={`Remove ${j.kind}`} onClick={() => act.run(() => api('DELETE', `/admin/jobs/${j.id}`))} />}
            </li>
          ))}
        </ul>
      )}
      {pages.pager(data?.jobs.length, data?.total)}
    </div>
  )
}

// Invitations (docs/plans/organisations.md, O1): admins, and a group's
// admins for their groups, invite by address; the person chooses their
// own sign-in from the mailed link. The server decides who sees and may
// change which invitation; the groups offered are the ones this person
// may invite into.
const INVITE_DAYS = [1, 3, 7, 14, 30]

function endsIn(iso: string, now = Date.now()): string {
  const days = Math.ceil((Date.parse(iso) - now) / 86_400_000)
  return days <= 1 ? 'Ends today' : `Ends in ${days} days`
}

export function Invites({ boot }: ScreenProps) {
  const { data, error, reload } = useData(() => api<Schemas['InvitesOutputBody']>('GET', '/admin/invites'))
  const [inviting, setInviting] = useState(false)
  const [menu, setMenu] = useState<{ at: { x: number; y: number }; inv: Schemas['Invite'] } | null>(null)
  const act = useAction(async (fn: () => Promise<void>) => fn())
  useUsable(data !== null)
  const list = useRows(data?.invites, (inv) => [inv.email, inv.displayName, ...(inv.groups ?? []).map((g) => g.name)].join(' '), 'Search invitations')
  const groupsOnly = !boot.user?.isAdmin
  return (
    <div className="stack">
      <div className="toolbar">
        {list.find ?? <span className="grow" />}
        <Button kind="primary" icon="plus" onClick={() => setInviting(true)} disabled={groupsOnly && (data?.groups ?? []).length === 0}>Invite</Button>
      </div>
      <ErrorText error={act.error} />
      {data === null ? <Waiting error={error} retry={reload} /> : (data.invites ?? []).length === 0 ? <Empty icon="mail" text="No open invitations" /> : (
        <ul className="list">
          {list.rows.map((inv) => (
            <li key={inv.id}>
              <span className="list-main">
                <Avatar name={inv.displayName || inv.email} />
                <span className="list-text">
                  <span className="list-title">{inv.displayName || inv.email}</span>
                  <span className="muted">{[inv.displayName ? inv.email : '', ...(inv.groups ?? []).map((g) => g.name)].filter(Boolean).join(' · ')}</span>
                </span>
              </span>
              <span className="badges">{inv.expired && <Badge tone="warn">Expired</Badge>}</span>
              {!inv.expired && <span className="muted list-meta hide-phone">{endsIn(inv.expiresAt)}</span>}
              <IconButton icon="more" label={`Actions for ${inv.email}`} onClick={(e) => { const r = e.currentTarget.getBoundingClientRect(); setMenu({ at: { x: r.right - 200, y: r.bottom + 4 }, inv }) }} />
            </li>
          ))}
        </ul>
      )}
      {list.pager}
      {menu && <RowMenu at={menu.at} close={() => setMenu(null)} actions={[
        { label: 'Resend', icon: 'mail', run: () => void act.run(async () => { await api('POST', `/admin/invites/${menu.inv.id}/resend`); toast('Sent'); await reload() }) },
        { label: 'Revoke', icon: 'trash', danger: true, run: () => void act.run(async () => {
          if (!(await ask(`Revoke the invitation to ${menu.inv.email}?`, 'Revoke'))) return
          await api('DELETE', `/admin/invites/${menu.inv.id}`)
          await reload()
        }) },
      ]} />}
      <InviteDialog open={inviting} groups={data?.groups ?? []} groupsOnly={groupsOnly} onClose={() => setInviting(false)} onSent={() => { setInviting(false); toast('Invitation sent'); void reload() }} />
    </div>
  )
}

function InviteDialog({ open, groups, groupsOnly, onClose, onSent }: { open: boolean; groups: Schemas['Group'][]; groupsOnly: boolean; onClose: () => void; onSent: () => void }) {
  const blank = { email: '', displayName: '', groupIds: [] as number[], days: 7 }
  const [f, setF] = useState(blank)
  const send = useAction(async () => {
    await api('POST', '/admin/invites', f)
    onSent()
  })
  useEffect(() => {
    if (open) {
      // A group's admin with one group invites into it.
      setF({ ...blank, groupIds: groupsOnly && groups.length === 1 ? [groups[0].id] : [] })
      send.setError(null)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open])
  return (
    <Dialog open={open} title="Invite" onClose={onClose}>
      <form className="stack" onSubmit={(e) => { e.preventDefault(); void send.run() }}>
        <Field label="Email" type="email" required maxLength={254} autoCapitalize="none" spellCheck={false} value={f.email} onChange={(e) => setF((x) => ({ ...x, email: e.target.value }))} autoFocus />
        <Field label="Name" maxLength={128} value={f.displayName} onChange={(e) => setF((x) => ({ ...x, displayName: e.target.value }))} />
        {groups.length > 0 && <GroupPicker groups={groups} value={f.groupIds} onChange={(groupIds) => setF((x) => ({ ...x, groupIds }))} />}
        <div className="field">
          <label htmlFor="invite-days">Valid for</label>
          <select id="invite-days" value={f.days} onChange={(e) => setF((x) => ({ ...x, days: Number(e.target.value) }))}>
            {INVITE_DAYS.map((d) => <option key={d} value={d}>{d === 1 ? '1 day' : `${d} days`}</option>)}
          </select>
        </div>
        <ErrorText error={send.error} />
        <div className="actions"><Button kind="primary" type="submit" busy={send.busy} disabled={groupsOnly && f.groupIds.length === 0}>Send</Button></div>
      </form>
    </Dialog>
  )
}

// Security (docs/plans/organisations.md, O2): two-factor required for
// everyone or for chosen groups, each with its grace period, and the ways
// that count. Nothing is required until a policy is saved here.
const WAYS: { id: string; title: string; icon: IconName }[] = [
  { id: 'totp', title: 'Authenticator app', icon: 'device' }, { id: 'passkey', title: 'Passkey', icon: 'fingerprint' }, { id: 'email_code', title: 'Emailed code', icon: 'mail' },
]

// The areas an AI policy can keep the Copilot out of (O8).
const AI_AREAS: { id: NonNullable<Schemas['Policy']['aiOffAreas']>[number]; title: string }[] = [
  { id: 'mail', title: 'Mail' }, { id: 'files', title: 'Files' }, { id: 'calendar', title: 'Calendar' }, { id: 'notes', title: 'Notes' },
]

function policySummary(p: Schemas['Policy']) {
  const grace = p.graceSignins === 0 || p.graceDays === 0 ? 'no grace' : `${p.graceSignins} sign-ins, ${p.graceDays} days`
  const parts = [p.twoFactor ? `Two-factor · ${grace}` : 'Two-factor not required']
  if (p.idleMinutes) parts.push(`Sign out after ${p.idleMinutes} min`)
  if (p.maxHours) parts.push(`Longest session ${p.maxHours} h`)
  if (p.ssoOnly) parts.push('Organisation sign-in only')
  if (p.mailMode === 'organisation') parts.push('Organisation mail only')
  if (p.mailMode === 'domains') parts.push(`Mail: ${(p.mailDomains ?? []).join(', ')}`)
  if (p.noLinks) parts.push('No public links')
  else {
    if (p.noPublish) parts.push('No publishing to the web')
    if (p.linkPassword) parts.push('Links need a password')
    if (p.linkDays) parts.push(`Links end within ${p.linkDays} ${p.linkDays === 1 ? 'day' : 'days'}`)
  }
  if (p.linksStopped) parts.push(`${p.linksStopped} ${p.linksStopped === 1 ? 'link stops' : 'links stop'}`)
  if (p.noGuests) parts.push('No guests')
  if (p.noFederation) parts.push('No other servers')
  if (p.watermarkLinks && !p.noLinks) parts.push('Links watermarked')
  if (p.watermarkViews) parts.push('Views watermarked')
  if (p.watermarkOffice && (p.watermarkLinks || p.watermarkViews)) parts.push('Office watermarked')
  if (p.auditReads) parts.push('Reads audited')
  if (p.keepDays) parts.push(`Deleted files kept ${p.keepDays} days`)
  if (p.copilotOff) parts.push('Copilot off')
  else {
    if (p.aiModels?.length) parts.push(`Models: ${p.aiModels.join(', ')}`)
    if (p.noWebSearch) parts.push('No web search')
    if (p.aiOffAreas?.length) parts.push(`Copilot kept out of ${p.aiOffAreas.join(', ')}`)
  }
  if (p.e2ee) parts.push(`${p.e2ee === 'required' ? 'End-to-end required' : 'End-to-end by default'}${p.plainFolders ? ` (${p.plainFolders} plain ${p.plainFolders === 1 ? 'folder' : 'folders'})` : ''}`)
  return parts.join(' · ')
}

export function Security() {
  const { data, error, reload } = useData(() => api<Schemas['PoliciesOutputBody']>('GET', '/admin/security'))
  const [open, setOpen] = useState<Schemas['Policy'] | 'new' | null>(null)
  const [preset, setPreset] = useState(false)
  const act = useAction(async (fn: () => Promise<void>) => fn())
  useUsable(data !== null)
  if (!data) return <Waiting error={error} retry={reload} />
  const methods = data.methods ?? []
  const setWay = (id: string, on: boolean) => void act.run(async () => {
    await api('PUT', '/admin/security/methods', { methods: WAYS.map((w) => w.id).filter((w) => (w === id ? on : methods.includes(w))) })
    await reload()
  })
  const policies = data.policies ?? []
  return (
    <div className="stack">
      <SettingsGroup title="Ways that count">
        {WAYS.map((w) => (
          <SettingRow key={w.id} icon={w.icon} title={w.title}>
            <Switch label={w.title} checked={methods.includes(w.id)} disabled={act.busy || (w.id === 'email_code' && !data.mailOn && !methods.includes(w.id))}
              onChange={(on) => setWay(w.id, on)} />
          </SettingRow>
        ))}
      </SettingsGroup>
      <ErrorText error={act.error} />
      <RegulatedDialog open={preset} onClose={() => setPreset(false)} onApplied={() => { setPreset(false); toast('Regulated preset applied to everyone'); void reload() }} />
      <SettingsGroup title="Policies" action={<>
        <Button onClick={() => setPreset(true)}>Regulated preset</Button>
        <Button kind="primary" icon="plus" onClick={() => setOpen('new')}>Add policy</Button>
      </>}>
      {policies.length === 0 ? <Empty icon="shield" text="No policies" /> : (
        <ul className="list">
          {policies.map((p) => (
            <li key={p.groupId}>
              <button className="list-main" onClick={() => setOpen(p)}>
                <span className="list-icon"><Icon name={p.groupId ? 'users' : 'shield'} /></span>
                <span className="list-text"><span className="list-title">{p.groupId ? p.groupName : 'Everyone'}</span><span className="muted">{policySummary(p)}</span></span>
              </button>
            </li>
          ))}
        </ul>
      )}
      </SettingsGroup>
      <ConnectedServers />
      <PolicyDialog open={open} groups={data.groups ?? []} models={data.models ?? []} taken={policies.map((p) => p.groupId)} onClose={() => setOpen(null)} onSaved={() => { setOpen(null); void reload() }} />
    </div>
  )
}

// The regulated preset (O11): what it sets, then Apply. It fills
// everyone's policy; every value stays editable in it afterwards.
function RegulatedDialog({ open, onClose, onApplied }: { open: boolean; onClose: () => void; onApplied: () => void }) {
  const [lines, setLines] = useState<string[] | null>(null)
  const load = useAction(async () => setLines((await api<Schemas['RegulatedOutputBody']>('GET', '/admin/security/regulated')).lines ?? []))
  useEffect(() => {
    if (open && lines === null) void load.run()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, lines])
  const apply = useAction(async () => {
    await api('POST', '/admin/security/regulated')
    onApplied()
  })
  return (
    <Dialog open={open} title="Regulated preset" onClose={onClose}>
      <div className="stack">
        {lines === null ? <Waiting error={load.error} retry={load.run} /> : <ul className="regulated-lines" aria-label="What it sets">{lines.map((l) => <li key={l}>{l}</li>)}</ul>}
        <ErrorText error={apply.error} />
        <div className="actions"><Button kind="primary" busy={apply.busy} disabled={!lines} onClick={() => void apply.run()}>Apply to everyone</Button></div>
      </div>
    </Dialog>
  )
}

function PolicyDialog({ open, groups, models, taken, onClose, onSaved }: { open: Schemas['Policy'] | 'new' | null; groups: Schemas['Group'][]; models: string[]; taken: number[]; onClose: () => void; onSaved: () => void }) {
  const existing = open && open !== 'new' ? open : null
  const choices = [{ id: 0, name: 'Everyone' }, ...groups].filter((g) => !taken.includes(g.id))
  const blank = { group: 0, twoFactor: true, graceSignins: 3, graceDays: 14, idleMinutes: 0, maxHours: 0, ssoOnly: false,
    mailMode: '' as NonNullable<Schemas['Policy']['mailMode']>, mailDomains: '', e2ee: '' as NonNullable<Schemas['Policy']['e2ee']>,
    noLinks: false, noPublish: false, linkPassword: false, linkDays: 0, noGuests: false, noFederation: false, auditReads: false, keepDays: 0,
    watermarkLinks: false, watermarkViews: false, watermarkOffice: false,
    copilotOff: false, aiModels: [] as string[], noWebSearch: false, aiOffAreas: [] as NonNullable<Schemas['Policy']['aiOffAreas']> }
  const [f, setF] = useState(blank)
  const save = useAction(async () => {
    const { group, mailDomains, ...rules } = f
    await api('PUT', `/admin/security/policies/${group}`, { ...rules, mailDomains: mailDomains.split(/[\s,]+/).filter(Boolean) })
    onSaved()
  })
  const remove = useAction(async () => {
    if (!(await ask(`Remove the policy for ${existing!.groupId ? existing!.groupName : 'everyone'}?`, 'Remove'))) return
    await api('DELETE', `/admin/security/policies/${existing!.groupId}`)
    onSaved()
  })
  useEffect(() => {
    if (!open) return
    save.setError(null)
    if (existing) setF({ group: existing.groupId, twoFactor: existing.twoFactor, graceSignins: existing.graceSignins, graceDays: existing.graceDays,
      idleMinutes: existing.idleMinutes ?? 0, maxHours: existing.maxHours ?? 0, ssoOnly: existing.ssoOnly ?? false,
      mailMode: existing.mailMode ?? '', mailDomains: (existing.mailDomains ?? []).join(', '), e2ee: existing.e2ee ?? '',
      noLinks: existing.noLinks ?? false, noPublish: existing.noPublish ?? false, linkPassword: existing.linkPassword ?? false, linkDays: existing.linkDays ?? 0,
      noGuests: existing.noGuests ?? false, noFederation: existing.noFederation ?? false, auditReads: existing.auditReads ?? false,
      keepDays: existing.keepDays ?? 0, copilotOff: existing.copilotOff ?? false, aiModels: existing.aiModels ?? [],
      noWebSearch: existing.noWebSearch ?? false, aiOffAreas: existing.aiOffAreas ?? [],
      watermarkLinks: existing.watermarkLinks ?? false, watermarkViews: existing.watermarkViews ?? false,
      watermarkOffice: existing.watermarkOffice ?? false })
    else setF({ ...blank, group: choices[0]?.id ?? 0 })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open])
  const num = (v: string, hi: number) => Math.max(0, Math.min(hi, Math.floor(Number(v) || 0)))
  return (
    <Dialog open={open !== null} title={existing ? (existing.groupId ? existing.groupName : 'Everyone') : 'Add policy'} onClose={onClose}>
      <form className="stack" onSubmit={(e) => { e.preventDefault(); void save.run() }}>
        {!existing && (
          <div className="field">
            <label htmlFor="policy-group">For</label>
            <select id="policy-group" value={f.group} onChange={(e) => setF({ ...f, group: Number(e.target.value) })}>
              {choices.map((g) => <option key={g.id} value={g.id}>{g.name}</option>)}
            </select>
          </div>
        )}
        <div className="setting">
          <span className="setting-label"><strong>Two-factor required</strong></span>
          <Switch label="Two-factor required" checked={f.twoFactor} onChange={(twoFactor) => setF({ ...f, twoFactor })} />
        </div>
        {f.twoFactor && (
          <div className="field-row">
            <Field label="Sign-ins allowed" type="number" inputMode="numeric" min={0} max={100} className="grow" value={f.graceSignins} onChange={(e) => setF({ ...f, graceSignins: num(e.target.value, 100) })} />
            <Field label="Days allowed" type="number" inputMode="numeric" min={0} max={365} className="grow" value={f.graceDays} onChange={(e) => setF({ ...f, graceDays: num(e.target.value, 365) })} />
          </div>
        )}
        <div className="field-row">
          <Field label="Sign out after (minutes)" type="number" inputMode="numeric" min={5} max={1440} placeholder="Off" className="grow"
            value={f.idleMinutes || ''} onChange={(e) => setF({ ...f, idleMinutes: num(e.target.value, 1440) })} />
          <Field label="Longest session (hours)" type="number" inputMode="numeric" min={1} max={8760} placeholder="Off" className="grow"
            value={f.maxHours || ''} onChange={(e) => setF({ ...f, maxHours: num(e.target.value, 8760) })} />
        </div>
        {/* The organisation's provider as the only way in (O10a); Hearth's
            admins keep their own sign-in. */}
        <div className="setting">
          <span className="setting-label">Organisation sign-in only</span>
          <Switch label="Organisation sign-in only" checked={f.ssoOnly} onChange={(ssoOnly) => setF({ ...f, ssoOnly })} />
        </div>
        {/* The mail policy: which mailboxes beside their own Hearth Mail one. */}
        <div className="field">
          <label htmlFor="policy-mail">Other mailboxes</label>
          <select id="policy-mail" value={f.mailMode} onChange={(e) => setF({ ...f, mailMode: e.target.value as typeof f.mailMode })}>
            <option value="">Any</option>
            <option value="domains">Allowed domains only</option>
            <option value="organisation">Organisation mail only</option>
          </select>
        </div>
        {f.mailMode === 'domains' && (
          <Field label="Allowed domains" required maxLength={2000} autoCapitalize="none" spellCheck={false} placeholder="hospital.org"
            value={f.mailDomains} onChange={(e) => setF({ ...f, mailDomains: e.target.value })} />
        )}
        {/* The sharing policy (O5): each a switch, the days one number. */}
        <div className="setting">
          <span className="setting-label">Public links</span>
          <Switch label="Public links" checked={!f.noLinks} onChange={(on) => setF({ ...f, noLinks: !on })} />
        </div>
        {!f.noLinks && (
          <>
            {/* Spaces published to the web (internal/spaces publish.go). */}
            <div className="setting">
              <span className="setting-label">Publish to the web</span>
              <Switch label="Publish to the web" checked={!f.noPublish} onChange={(on) => setF({ ...f, noPublish: !on })} />
            </div>
            <div className="setting">
              <span className="setting-label">Links need a password</span>
              <Switch label="Links need a password" checked={f.linkPassword} onChange={(linkPassword) => setF({ ...f, linkPassword })} />
            </div>
            <span className="muted">Links sent for signing do not ask for a password.</span>
            <Field label="Links end within (days)" type="number" inputMode="numeric" min={1} max={365} placeholder="No limit"
              value={f.linkDays || ''} onChange={(e) => setF({ ...f, linkDays: num(e.target.value, 365) })} />
          </>
        )}
        <div className="setting">
          <span className="setting-label">Guests</span>
          <Switch label="Guests" checked={!f.noGuests} onChange={(on) => setF({ ...f, noGuests: !on })} />
        </div>
        <div className="setting">
          <span className="setting-label">Other servers</span>
          <Switch label="Other servers" checked={!f.noFederation} onChange={(on) => setF({ ...f, noFederation: !on })} />
        </div>
        {/* Watermarks (O5): the viewer and the time on PDFs and pictures
            shown through links, or opened view only by the people
            covered; Office's secure view too. The server cannot read
            end-to-end files, so they are never marked. */}
        {!f.noLinks && (
          <div className="setting">
            <span className="setting-label">Watermark links</span>
            <Switch label="Watermark links" checked={f.watermarkLinks} onChange={(watermarkLinks) => setF({ ...f, watermarkLinks })} />
          </div>
        )}
        <div className="setting">
          <span className="setting-label">Watermark view-only files</span>
          <Switch label="Watermark view-only files" checked={f.watermarkViews} onChange={(watermarkViews) => setF({ ...f, watermarkViews })} />
        </div>
        {((f.watermarkLinks && !f.noLinks) || f.watermarkViews) && (
          <>
            <div className="setting">
              <span className="setting-label">Watermark in Office</span>
              <Switch label="Watermark in Office" checked={f.watermarkOffice} onChange={(watermarkOffice) => setF({ ...f, watermarkOffice })} />
            </div>
            <p className="muted">PDFs and pictures only; never end-to-end files.</p>
          </>
        )}
        {/* The audit of reads (O6): off by default, personal data about staff. */}
        <div className="setting">
          <span className="setting-label">Audit reads</span>
          <Switch label="Audit reads" checked={f.auditReads} onChange={(auditReads) => setF({ ...f, auditReads })} />
        </div>
        {/* The AI policy (O8): the Copilot, its models, web search, areas. */}
        <div className="setting">
          <span className="setting-label">Copilot</span>
          <Switch label="Copilot" checked={!f.copilotOff} onChange={(on) => setF({ ...f, copilotOff: !on })} />
        </div>
        {!f.copilotOff && (
          <>
            {models.length > 1 && (
              <fieldset className="choice">
                <legend>Models</legend>
                {models.map((m) => (
                  <label key={m}>
                    <input type="checkbox" checked={f.aiModels.includes(m)}
                      onChange={(e) => setF({ ...f, aiModels: e.target.checked ? [...f.aiModels, m] : f.aiModels.filter((x) => x !== m) })} />
                    {m}
                  </label>
                ))}
              </fieldset>
            )}
            <div className="setting">
              <span className="setting-label">Web search</span>
              <Switch label="Web search" checked={!f.noWebSearch} onChange={(on) => setF({ ...f, noWebSearch: !on })} />
            </div>
            <fieldset className="choice">
              <legend>Copilot may reach</legend>
              {AI_AREAS.map((a) => (
                <label key={a.id}>
                  <input type="checkbox" checked={!f.aiOffAreas.includes(a.id)}
                    onChange={(e) => setF({ ...f, aiOffAreas: e.target.checked ? f.aiOffAreas.filter((x) => x !== a.id) : [...f.aiOffAreas, a.id] })} />
                  {a.title}
                </label>
              ))}
            </fieldset>
            <p className="muted">Health data needs an agreement with each model's provider (a BAA or a DPA).</p>
          </>
        )}
        {/* Retention (O7): deleted files and old versions kept so long. */}
        <Field label="Keep deleted files (days)" type="number" inputMode="numeric" min={1} max={36500} placeholder="As usual"
          value={f.keepDays || ''} onChange={(e) => setF({ ...f, keepDays: num(e.target.value, 36500) })} />
        {/* The encryption policy for folders made at the top of one's
            files (O4): never encryption at rest for the whole server. */}
        <div className="field">
          <label htmlFor="policy-e2ee">New folders</label>
          <select id="policy-e2ee" value={f.e2ee} onChange={(e) => setF({ ...f, e2ee: e.target.value as typeof f.e2ee })}>
            <option value="">As each person chooses</option>
            <option value="default">End-to-end by default</option>
            <option value="required">End-to-end required</option>
          </select>
        </div>
        {f.e2ee && <p className="muted">No previews, search, Copilot or Office in end-to-end folders.</p>}
        <ErrorText error={save.error ?? remove.error} />
        <div className="actions">
          {existing && <Button kind="danger" type="button" busy={remove.busy} onClick={() => void remove.run()}>Remove</Button>}
          <Button kind="primary" type="submit" busy={save.busy} disabled={!existing && choices.length === 0}>Save</Button>
        </div>
      </form>
    </Dialog>
  )
}

// GroupPicker ticks groups: for a new account, an invitation, someone's
// groups, and the groups accounts made from the sign-in page join
// (SignInProvider.tsx, which loads this chunk for it rather than a chunk
// of its own: each new chunk's name lands in the first page). Real form
// checkboxes, not row selection (AGENTS.md, "Lists: selecting rows").
export function GroupPicker({ groups, value, onChange, legend = 'Groups', disabled }: {
  groups: { id: number; name: string }[]; value: number[]; onChange: (v: number[]) => void; legend?: string
  // disabled: while a tick is being saved. Each sends the whole list, and a
  // second from the list before the first would take that one back.
  disabled?: boolean
}) {
  return (
    <fieldset className="choice" disabled={disabled}>
      <legend>{legend}</legend>
      {groups.map((g) => (
        <label key={g.id}>
          <input type="checkbox" checked={value.includes(g.id)} onChange={(e) => onChange(e.target.checked ? [...value, g.id] : value.filter((x) => x !== g.id))} />
          {g.name}
        </label>
      ))}
    </fieldset>
  )
}
