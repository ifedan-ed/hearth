// NoAccess says that a link's page cannot be opened by the account signed
// in, which account that is, and what can be done: sign in as somebody
// else and come back to the same address, or go to the dashboard; for a
// space, ask to join it (docs/decisions.md, "No access, and asking to
// join").
//
// Every line covers both "it does not exist" and "you may not", as the
// server's answer does (404 for either, internal/fault): the page never
// tells a stranger that something is there. An address no module owns is
// a plain "Not found".
import { useEffect, useState, type ReactNode } from 'react'
import { api, ApiError } from '../api/client'
import { currentBoot, offered } from '../lib/boot'
import { inApp } from '../lib/inApp'
import { Link, navigate } from '../lib/router'
import { useTitle } from '../lib/title'
import { Icon, type IconName } from '../ui/icons'
import { Button, ErrorText, Loading, useAction } from '../ui/ui'
import { NotNow } from '../ui/waiting'
import type { HearthModule } from './modules'
import { useRegistry } from './registry'
import { switchAccount } from './signout'

// The shell signs out, and an app's sign-in page changes account, through
// this chunk (one name on the first page, not two).
export { signOut, switchAccount } from './signout'

const orShared = (thing: string) => `This ${thing} doesn't exist, or isn't shared with you`

// What a screen could not open: its icon and its line.
const things = {
  board: ['deck', orShared('board')],
  chat: ['chat', "This chat doesn't exist, or you're not in it"],
  chatLink: ['chat', 'This link does not work'],
  contact: ['contacts', orShared('contact')],
  copilotChat: ['sparkles', orShared('chat')],
  event: ['calendar', orShared('event')],
  interview: ['people', "This interview day doesn't exist, or isn't yours"],
  season: ['people', "This season doesn't exist, or isn't yours"],
  file: ['file', "This file or folder doesn't exist, or isn't shared with you any more"],
  document: ['file', "This document isn't shared with you any more"],
  form: ['forms', orShared('form')],
  library: ['references', orShared('library')],
  list: ['table', orShared('list')],
  meeting: ['video', "This meeting doesn't exist, or you weren't invited to it"],
  notebook: ['notebook', "This notebook doesn't exist, or isn't shared with you any more"],
  note: ['doc', orShared('page')],
  bookingPage: ['calendar', "This booking page doesn't exist, or belongs to another account"],
  poll: ['checklist', "This poll doesn't exist, or belongs to another account"],
  organisation: ['users', "This organisation doesn't exist, or you're not in it"],
  page: ['pageEdit', orShared('page')],
  reference: ['references', orShared('reference')],
  setting: ['settings', "This setting isn't available to this account"],
  admin: ['shield', 'Only administrators can open this page'],
  signing: ['sign', "This signing request doesn't exist, or belongs to another account"],
  space: ['spaces', "This space doesn't exist, or you're not a member"],
  table: ['table', orShared('table')],
  task: ['checkSquare', orShared('task')],
  team: ['users', "This team doesn't exist, or you're not in it"],
} satisfies Record<string, [IconName, string]>

export type NoAccessProps = {
  // path: from the shell, an address none of the person's modules owns.
  path?: string
  // what: from a screen, the thing it could not open; error: why. Only a
  // refusal is a matter of access: any other failure is said as it is.
  what?: keyof typeof things
  error?: unknown
  // space: the address of a space to ask to join.
  space?: string
  // children: a screen's own way on (Back to chats).
  children?: ReactNode
}

// refusal: the server's answer for what is not there or not for the person.
const refusal = (e: unknown) => e instanceof ApiError && (e.status === 404 || e.code === 'forbidden')

export default function NoAccess({ path, what, error, space, children }: NoAccessProps) {
  if (path === '/signin/sso/done') return <Confirmed />
  // On a phone a chat's address hides the list and the header's row, so
  // even a stale link needs the way back.
  if (what === 'chat' || what === 'chatLink') children = <Button icon="back" onClick={() => navigate('/talk', true)}>Back to chats</Button>
  if (error && !refusal(error)) return <><NotNow error={error} retry={async () => location.reload()} />{children && <div className="empty">{children}</div>}</>
  if (path === undefined) return <Said icon={things[what!][0] as IconName} text={things[what!][1]} space={space}>{children}</Said>
  return <main className="app-frame no-nav"><div className="app-content"><Address path={path} /></div></main>
}

// Confirmed ends a confirmation through the organisation's provider, which
// comes back to /signin/sso/done in the window it opened: it tells the
// page that opened it and closes (internal/sso, ConfirmPassword.tsx);
// opened by hand it goes to the dashboard. Here, as no module owns the
// address and the first page then holds nothing for it.
function Confirmed() {
  useEffect(() => {
    if (window.opener) {
      window.opener.postMessage({ hearthSSO: new URLSearchParams(location.search).get('ok') === '1' }, location.origin)
      window.close()
    }
    navigate('/', true)
  }, [])
  return <Loading />
}

// ownerOf is the module an address belongs to, the person's or not (the
// registry's moduleFor leaves out those they do not have).
export function ownerOf(modules: HearthModule[], path: string): HearthModule | undefined {
  return modules.filter((m) => m.route && m.screen && (path === m.route || (m.route !== '/' && path.startsWith(m.route + '/'))))
    .sort((a, b) => b.route!.length - a.route!.length)[0]
}

// Address is a whole address: of an app this server or the person does not
// have, of Administration, or of nothing.
function Address({ path }: { path: string }) {
  const owner = ownerOf(useRegistry().all, path)
  if (!owner) return <Said icon="info" text="Not found" plain />
  if (owner.id === 'admin') return <Said icon="shield" text={things.admin[1]} />
  // Switched off for everybody (Administration, Apps): no other account
  // would see more.
  if (!offered(owner.id)) return <Said icon={owner.icon} text={`${owner.name} is turned off on this server`} plain />
  return <Said icon={owner.icon} text={`${owner.name} isn't available to this account`}>{currentBoot()?.user?.isAdmin && <Link href="/admin/apps" className="btn btn-secondary">Apps on this server</Link>}</Said>
}

// plain: a wrong address, where another account would see no more.
function Said({ icon, text, space, plain, children }: { icon: IconName; text: string; space?: string; plain?: boolean; children?: ReactNode }) {
  const me = currentBoot()?.user
  useTitle(text)
  const swap = useAction(switchAccount)
  return (
    <div className="empty" data-no-access>
      <Icon name={icon} size={32} />
      <p role="heading" aria-level={1}>{text}</p>
      {me && !plain && <span className="muted">Signed in as {me.displayName || me.username}{me.displayName && me.displayName !== me.username && ` (${me.username})`}</span>}
      {space && me?.kind !== 'guest' && <Join key={space} space={space} />}
      <ErrorText error={swap.error} />
      <div className="actions">
        {children}
        {!plain && !inApp && <Button busy={swap.busy} onClick={() => void swap.run()}>Switch account</Button>}
        <Link href="/" className="btn btn-secondary">Dashboard</Link>
      </div>
    </div>
  )
}

// Join asks a space's managers to let the person in. What it says after
// is the same for a space that is not there: the server does not tell.
function Join({ space }: { space: string }) {
  const [asked, setAsked] = useState(false)
  const ask = useAction(async () => {
    await api('POST', `/space-at/${encodeURIComponent(space)}/join`)
    setAsked(true)
  })
  if (asked) return <span role="status">If this space exists, its managers will see your request</span>
  return (
    <>
      <ErrorText error={ask.error} />
      <Button kind="primary" busy={ask.busy} onClick={() => void ask.run()}>Ask to join</Button>
    </>
  )
}
