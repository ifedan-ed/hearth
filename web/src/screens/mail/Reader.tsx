// The open conversation: its toolbar (archive, delete, junk, snooze,
// move, print, star), the messages as cards (unread and the latest open,
// the rest folded), and Reply, Reply all and Forward under them. Each
// card has its people by header (From, To, Cc, Bcc, Reply-To; a name
// opens the person's card, Person.tsx), attachments (open, download, save to
// Files), an invitation's card, "Add to calendar", contact details from
// the signature, and unsubscribe.
import { offered } from '../../lib/boot'
import { warmComposer } from './composerCode'
import { DocumentView, isPDF } from '../files/DocumentView'
import { filesApi } from '../files/fapi'
import { currentBoot } from '../../lib/boot'
import { lazy, Suspense, useEffect, useMemo, useRef, useState } from 'react'
import { navigate } from '../../lib/router'
import { Icon, type IconName } from '../../ui/icons'
import { ask, Button, IconButton } from '../../ui/ui'
import { Link } from '../../lib/router'
import { archive, canSnooze, isThreadFlagged, markJunk, markUnread, snooze, snoozeOf, snoozing, stepSelection, selectionPosition, toggleFlag, trash, unsnooze } from './core/actions'
import { displayName, formatAddress } from './core/address'
import { bodyTextOf, editDraft, replyTo } from './core/composer'
import { checkKnown, known } from './core/contacts'
import { fileSize, longDate, shortDate } from './core/format'
import { eventHints, type EventHint } from './core/eventHints'
import { blockSender, canFilter } from './core/filters'
import { attachedFiles, cidName } from './core/html'
import { calendarPart } from './core/invitations'
import { mailboxLabel, orderMailboxes } from './core/mailboxes'
import { cancelScheduled, pendingSend } from './core/outgoing'
import { printEmails } from './core/print'
import { readSignature, type SignatureDetails } from './core/signature'
import { account, client, connOf, handleError, isGroup, refOf, sharedOf, splitRef, state, threadRefOf } from './core/state'
import { closeThread, currentRole, findSimilar, loadBodies, mailboxById, moveThreads, refreshAccount, roleMailbox, setKeyword, threadEmails } from './core/store'
import { showError, showSuccess } from './core/toast'
import type { Email, EmailAddress, EmailBodyPart } from './core/types'
import { unsubscribe, unsubscribeWay } from './core/unsubscribe'
import { whenText } from './core/when'
import { checkHints, putSaveRule, saveAll, saveToFiles, type HintPlace } from './core/api'
import { Frame } from './Frame'
import { Invitation } from './Invitation'
import type { Layout } from './Mail'
import { AccountDot, MailAvatar, MenuButton, WhenDialog } from './parts'
import { Person } from './Person'
import { FolderPicker } from './FilePicker'
import '../../ui/shared.css'

const EventDialog = lazy(() => import('./EventDialog'))
const ContactDialog = lazy(() => import('./ContactDialog'))

// onBack: a phone's way out of the conversation.
export function Reader({ layout, onBack }: { layout: Layout; onBack: () => void }) {
  const threadRef = state.selectedThread
  // A draft opens in the composer wherever it is met (core/open.ts), not
  // here: a reply being written is not part of the conversation read.
  const all = threadRef ? threadEmails(threadRef) : []
  const messages = all.some((m) => !m.keywords.$draft) ? all.filter((m) => !m.keywords.$draft) : all
  const latest = messages.at(-1)
  const acct = threadRef ? splitRef(threadRef).acct : ''
  const [expanded, setExpanded] = useState<Set<string>>(new Set())
  const scroller = useRef<HTMLDivElement>(null)

  // A newly opened conversation: unread messages and the latest open.
  useEffect(() => {
    const open = new Set<string>()
    for (const m of messages) if (!m.keywords.$seen) open.add(refOf(m))
    if (latest) open.add(refOf(latest))
    setExpanded(open)
    void checkKnown(messages.flatMap((m) => m.from ?? []).map((a) => a.email))
    scroller.current?.scrollTo({ top: 0 })
    // Only when another conversation opens.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [threadRef])

  if (!threadRef || messages.length === 0) {
    return (
      <section className="mail-reader empty" aria-label="Conversation">
        {state.threadLoading ? <span className="mail-spinner" /> : <div className="mail-empty"><Icon name="mail" size={34} /><p>No conversation selected</p></div>}
      </section>
    )
  }
  const subject = latest?.subject || messages[0]?.subject || '(no subject)'
  const flagged = isThreadFlagged(threadRef)
  const role = currentRole()
  const position = selectionPosition()
  const toggle = (ref: string) => {
    const next = new Set(expanded)
    if (next.has(ref)) next.delete(ref)
    else next.add(ref)
    setExpanded(next)
  }
  const allOpen = messages.length > 1 && messages.every((m) => expanded.has(refOf(m)))
  const here = state.view?.kind === 'mailbox' ? state.view.mailboxId : null
  const targets = orderMailboxes(account(acct)?.mailboxes ?? []).filter(({ mailbox }) => mailbox.id !== here)
  const people = [...new Set(messages.flatMap((m) => [...(m.from ?? []), ...(m.to ?? []), ...(m.cc ?? [])]).map((a) => a.email.toLowerCase()))]
    .filter((e) => !ownOf(acct).has(e))

  const printThread = async () => {
    await loadBodies(messages.map(refOf))
    const all = threadEmails(threadRef)
    printEmails(all, await cidsOf(all))
  }

  return (
    <section className="mail-reader" aria-label="Conversation">
      <header className="mail-reader-bar">
        {layout === 'phone' && <IconButton icon="back" label="Back" onClick={onBack} />}
        <div className="mail-tools" role="toolbar" aria-label="Conversation">
          {role !== 'archive' && <Tool icon="archive" label="Archive (e)" onClick={() => void archive(threadRef)} />}
          <Tool icon="trash" label="Delete (#)" onClick={() => trash(threadRef)} />
          {role !== 'junk' && <Tool icon="junk" label="Junk (!)" onClick={() => markJunk(threadRef)} />}
          {canSnooze(role, acct) && <Tool icon="snooze" label="Snooze (b)" onClick={() => { snoozing.thread = threadRef }} />}
          <MenuButton icon="folderInput" label="Move to" align="left">
            {(close) => targets.map(({ mailbox, depth }) => (
              <button key={mailbox.id} type="button" role="menuitem" style={{ paddingLeft: 12 + depth * 14 }} onClick={() => { close(); void moveThreads([threadRef], mailbox.id) }}>{mailboxLabel(mailbox)}</button>
            ))}
          </MenuButton>
          {layout !== 'phone' && <Tool icon="print" label="Print" onClick={() => void printThread()} />}
          <span className="mail-tools-sep" />
          <Tool icon="mail" label="Mark as unread (u)" onClick={() => { markUnread(threadRef); closeThread() }} />
          <button type="button" className={`icon-btn${flagged ? ' on' : ''}`} aria-label="Star" title="Star (s)" aria-pressed={flagged} onClick={() => toggleFlag(threadRef)}>
            <Icon name="star" size={19} filled={flagged} />
          </button>
          {people.length > 0 && offered('calendar') && <Tool icon="calendarDay" label="Schedule a meeting" onClick={() => navigate(`/calendar/new?${people.map((p) => `attendee=${encodeURIComponent(p)}`).join('&')}`)} />}
        </div>
        {layout !== 'phone' && position && (
          <div className="mail-reader-nav">
            <span className="muted">{position.index + 1} / {position.count}</span>
            <IconButton icon="chevronUp" label="Previous (k)" disabled={position.index === 0} onClick={() => stepSelection(-1)} />
            <IconButton icon="chevronDown" label="Next (j)" disabled={position.index >= position.count - 1} onClick={() => stepSelection(1)} />
          </div>
        )}
      </header>
      <div ref={scroller} className="mail-reader-scroll">
        <div className="mail-reader-column">
          <div className="mail-reader-heading">
            <h2>{subject}</h2>
            <div className="mail-reader-meta">
              {/* The mailbox it arrived in, as a chip in that mailbox's colour. */}
              {state.accounts.length > 1 && account(acct) && <span className="mail-reader-acct" title="Mailbox"><AccountDot colour={account(acct)!.colour} />{account(acct)!.username}</span>}
              {messages.length > 1 && (
                <button type="button" className="mail-link" onClick={() => setExpanded(allOpen ? new Set(latest ? [refOf(latest)] : []) : new Set(messages.map(refOf)))}>
                  {allOpen ? 'Collapse' : `${messages.length} messages`}
                </button>
              )}
            </div>
          </div>
          {messages.map((m) => <Card key={refOf(m)} email={m} expanded={expanded.has(refOf(m))} onToggle={() => toggle(refOf(m))} />)}
          {latest && (
            <div className="mail-reply-bar">
              <Button icon="reply" onPointerDown={warmComposer} onClick={() => void replyTo('reply', latest)}>Reply</Button>
              <Button icon="replyAll" onPointerDown={warmComposer} onClick={() => void replyTo('replyAll', latest)}>Reply all</Button>
              <Button icon="forward" onPointerDown={warmComposer} onClick={() => void replyTo('forward', latest)}>Forward</Button>
            </div>
          )}
        </div>
      </div>
      <SnoozePicker />
    </section>
  )
}

function Tool({ icon, label, onClick }: { icon: IconName, label: string, onClick: () => void }) {
  return <button type="button" className="icon-btn" aria-label={label.replace(/ \(.\)$/, '')} title={label} onClick={onClick}><Icon name={icon} size={19} /></button>
}

/** The snooze time picker, for the toolbar's alarm clock and "b". */
function SnoozePicker() {
  const thread = snoozing.thread
  return <WhenDialog kind="snooze" open={!!thread} onClose={() => { snoozing.thread = null }} onPick={(at) => { if (thread) void snooze(thread, at) }} />
}

/** An account's own addresses, lower-case. */
function ownOf(acct: string): Set<string> {
  const a = account(acct)
  return new Set([a?.username ?? '', ...(a?.identities ?? []).map((i) => i.email)].map((x) => x.toLowerCase()))
}

async function cidsOf(list: Email[]): Promise<Record<string, string>> {
  const out: Record<string, string> = {}
  for (const e of list) {
    for (const p of e.attachments ?? []) {
      if (!p.cid || !p.blobId) continue
      try {
        out[cidName(p.cid)] = await client(e.acct).blobObjectUrl(p.blobId, p.name ?? 'image', p.type)
      } catch {
        // A missing picture leaves a gap in the print.
      }
    }
  }
  return out
}

function Card({ email, expanded, onToggle }: { email: Email, expanded: boolean, onToggle: () => void }) {
  const sender = email.from?.[0]
  const own = ownOf(email.acct)
  const recipients = [...(email.to ?? []), ...(email.cc ?? []), ...(email.bcc ?? [])]
  const files = attachedFiles(email)
  const flagged = !!email.keywords.$flagged
  const fromMe = !!sender && own.has(sender.email.toLowerCase())
  // In a group mailbox only: there the Sender is the member who wrote for
  // the group. Elsewhere a Sender is a mailing list's or a relay's, and
  // mail reads as it always did.
  const by = isGroup(email.acct) ? email.sender?.[0] : undefined
  const sentBy = by && by.email.toLowerCase() !== sender?.email.toLowerCase() ? by : null
  const isKnown = sender ? known.get(sender.email.toLowerCase()) : undefined
  const [adding, setAdding] = useState<EventHint | null>(null)
  const [contact, setContact] = useState<SignatureDetails | null>(null)
  const body = useMemo(() => {
    if (!email.bodyValues || calendarPart(email)) return null
    const value = (parts: EmailBodyPart[] | undefined) => (parts ?? []).map((p) => (p.partId ? email.bodyValues?.[p.partId]?.value ?? '' : '')).join('\n')
    const html = value(email.htmlBody?.filter((p) => p.type === 'text/html'))
    const text = value(email.textBody?.filter((p) => p.type === 'text/plain')) || bodyTextOf(email)
    return { html, text }
  }, [email])
  const hints = useMemo(() => (body ? eventHints(email.subject ?? '', body.html, body.text, new Date(email.receivedAt), Intl.DateTimeFormat().resolvedOptions().timeZone) : []), [email, body])
  // Whether each suggestion is saved already, and the meeting link: asked
  // again after one is saved here.
  const [saved, setSaved] = useState(0)
  const [checked, setChecked] = useState<{ found: (HintPlace | null)[], meeting: string } | null>(null)
  useEffect(() => {
    setChecked(null)
    if (!hints.length || !body) return
    let gone = false
    checkHints(hints, `${body.text}\n${body.html}`).then((r) => { if (!gone) setChecked(r) }, () => undefined)
    return () => { gone = true }
  }, [hints, body, saved])
  const signature = useMemo(() => (email.bodyValues && sender && !fromMe ? readSignature(bodyTextOf(email), sender) : null), [email, sender, fromMe])
  const way = fromMe ? null : unsubscribeWay(email)
  const unsubscribed = !!email.keywords.$unsubscribed
  const canBlock = !fromMe && !!sender && canFilter(email.acct)

  const doUnsubscribe = async () => {
    if (!way || !(await ask(displayName(sender), 'Unsubscribe', false))) return
    try { showSuccess(await unsubscribe(email, way)) } catch (e) { handleError(e, email.acct) }
  }
  const doBlock = async () => {
    const address = sender?.email
    if (!address || !(await ask(address, 'Block sender'))) return
    try {
      // A conversation of theirs alone leaves the view at once, as with
      // Junk; one others wrote in stays, and only their mail goes.
      const theirs = threadEmails(threadRefOf(email)).every((e) => ownOf(e.acct).has(e.from?.[0]?.email.toLowerCase() ?? '') || e.from?.[0]?.email.toLowerCase() === address.toLowerCase())
      if (theirs && !email.mailboxIds[roleMailbox(email.acct, 'junk')?.id ?? '']) markJunk(threadRefOf(email))
      await blockSender(email.acct, address)
      showSuccess(`Blocked ${address}`)
    } catch (e) {
      handleError(e, email.acct)
    }
  }
  // Who it went to, by header; Reply-To only when answers go elsewhere.
  // (Drawn with a no-break space after each header's word, so a line
  // never ends on "reply to" with the name on the next.)
  const answersTo = (email.replyTo ?? []).filter((a) => a.email.toLowerCase() !== sender?.email.toLowerCase())
  const fields: [string, EmailAddress[]][] = [['to', email.to ?? []], ['cc', email.cc ?? []], ['bcc', email.bcc ?? []], ['reply to', answersTo]]

  return (
    <article className={`mail-card${expanded ? ' open' : ''}${email.keywords.$seen ? '' : ' unread'}`}>
      <header className="mail-card-head" onClick={onToggle}>
        <MailAvatar address={sender} size={expanded ? 38 : 30} />
        <div className="mail-card-who">
          <div className="mail-card-line">
            {sender ? <Person a={sender} className="mail-card-name" /> : <span className="mail-card-name">(unknown)</span>}
            {expanded && sender && displayName(sender) !== sender.email && <span className="mail-card-addr muted">{sender.email}</span>}
            {/* Sent for the From address by someone else: the member who wrote from a group mailbox. */}
            {expanded && sentBy && <span className="mail-card-addr mail-card-sentby muted" title={sentBy.email}>Sent by <Person a={sentBy} /></span>}
            {expanded && sender && !fromMe && isKnown === false && !signature && (
              <button type="button" className="mail-chip" onClick={(e) => { e.stopPropagation(); setContact({ name: sender.name ?? '', phone: '', title: '', org: '', address: '', url: '' }) }}>
                <Icon name="userPlus" size={14} />Save contact
              </button>
            )}
            {expanded && signature && (
              <button type="button" className="mail-chip" onClick={(e) => { e.stopPropagation(); setContact(signature) }}>
                <Icon name="idCard" size={14} />{isKnown ? 'Update contact' : 'Contact details'}
              </button>
            )}
            {expanded && way && (
              <button type="button" className="mail-chip" disabled={unsubscribed} onClick={(e) => { e.stopPropagation(); void doUnsubscribe() }}>
                <Icon name="mailMinus" size={14} />{unsubscribed ? 'Unsubscribed' : 'Unsubscribe'}
              </button>
            )}
          </div>
          {expanded
            ? <div className="mail-card-to muted" title={recipients.map(formatAddress).join(', ')}>{fields.map(([label, list]) => list.length > 0 && (
              <span key={label} className="mail-card-field">{label}{'\u00a0'}{list.map((a, i) => (
                <span key={a.email + i}>{i > 0 && ', '}{own.has(a.email.toLowerCase()) ? 'me' : <Person a={a} />}</span>
              ))}</span>
            ))}{recipients.length === 0 && 'to'}</div>
            : <div className="mail-card-preview muted">{email.preview}</div>}
        </div>
        <time className="mail-card-date muted" dateTime={email.receivedAt} title={longDate(email.receivedAt)}>{expanded ? longDate(email.receivedAt) : shortDate(email.receivedAt)}</time>
        {expanded && (
          <div className="mail-card-actions" onClick={(e) => e.stopPropagation()}>
            <button type="button" className={`icon-btn${flagged ? ' on' : ''}`} aria-label="Star" title="Star" aria-pressed={flagged} onClick={() => void setKeyword([refOf(email)], '$flagged', !flagged)}><Icon name="star" size={18} filled={flagged} /></button>
            <IconButton icon="reply" label="Reply" onPointerDown={warmComposer} onClick={() => void replyTo('reply', email)} />
            <MenuButton icon="more" label="More">
              {(close) => (
                <div onClick={close}>
                  <button type="button" role="menuitem" onClick={() => void replyTo('replyAll', email)}><Icon name="replyAll" size={17} />Reply all</button>
                  <button type="button" role="menuitem" onClick={() => void replyTo('forward', email)}><Icon name="forward" size={17} />Forward</button>
                  <button type="button" role="menuitem" onClick={() => void setKeyword([refOf(email)], '$seen', false)}><Icon name="mail" size={17} />Mark as unread</button>
                  <button type="button" role="menuitem" onClick={() => void findSimilar(refOf(email))}><Icon name="sparkles" size={17} />Similar messages</button>
                  <button type="button" role="menuitem" onClick={async () => printEmails([email], await cidsOf([email]))}><Icon name="print" size={17} />Print</button>
                  {way && !unsubscribed && <button type="button" role="menuitem" onClick={() => void doUnsubscribe()}><Icon name="mailMinus" size={17} />Unsubscribe</button>}
                  {canBlock && <button type="button" role="menuitem" onClick={() => void doBlock()}><Icon name="ban" size={17} />Block sender</button>}
                </div>
              )}
            </MenuButton>
          </div>
        )}
      </header>
      {expanded && (
        <div className="mail-card-body">
          {!email.bodyValues ? <div className="mail-card-loading"><span className="skeleton" /><span className="skeleton" /></div> : (
            <>
              <Status email={email} />
              {calendarPart(email) && !isGroup(email.acct) && offered('calendar') && <Invitation email={email} />}
              {offered('calendar') && hints.map((h, i) => {
                const at = checked?.found[i]
                const url = h.url || checked?.meeting || undefined
                const deadline = h.kind === 'deadline'
                return (
                  <div key={i} className="mail-hint">
                    <Icon name={deadline ? 'clock' : 'calendarPlus'} size={17} />
                    <span className="mail-hint-text"><span>{deadline ? `Due ${hintLabel(h)}` : hintLabel(h)}</span> · {h.title}</span>
                    <span className="mail-hint-actions">
                      {url && !deadline && <a className="btn btn-secondary" href={url} target="_blank" rel="noopener noreferrer"><Icon name="video" size={17} /><span>Join</span></a>}
                      {at
                        ? <Link className="mail-hint-done" href={at.kind === 'task' ? '/tasks' : `/calendar/day/${at.day}`}><Icon name="check" size={16} />{at.kind === 'task' ? 'In your tasks' : 'In your calendar'}</Link>
                        : <Button onClick={() => setAdding({ ...h, url })}>{deadline ? 'Remind me' : 'Add to calendar'}</Button>}
                    </span>
                  </div>
                )
              })}
              <Frame email={email} />
              {files.length > 0 && <div className="mail-files">{files.map((p) => <Attachment key={p.blobId ?? p.partId ?? ''} part={p} acct={email.acct} />)}</div>}
              {files.filter((p) => p.blobId).length > 1 && <SaveAll email={email} sender={fromMe ? undefined : sender?.email} />}
            </>
          )}
        </div>
      )}
      <Suspense fallback={null}>
        {adding && <EventDialog hint={adding} onClose={() => setAdding(null)} onSaved={() => setSaved((n) => n + 1)} />}
        {contact && sender && <ContactDialog email={sender.email} details={contact} exists={!!isKnown} onClose={() => setContact(null)} />}
      </Suspense>
    </article>
  )
}

/** "Thu, Mar 9, 03:00 PM"; the year too when it is not this one. */
function hintLabel(h: EventHint): string {
  const year = h.start.slice(0, 4) !== String(new Date().getFullYear()) ? { year: 'numeric' as const } : {}
  const day = { weekday: 'short', day: 'numeric', month: 'short', timeZone: 'UTC', ...year } as const
  if (h.allDay) return new Date(`${h.start}T12:00:00Z`).toLocaleDateString(undefined, day)
  const d = new Date(`${h.start}:00Z`)
  return `${d.toLocaleDateString(undefined, day)}, ${d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit', timeZone: 'UTC' })}`
}

/**
 * A line above the body for mail Hearth holds: "Sends Mon 08:00" with
 * Cancel send, "Snoozed until" with Unsnooze, "No reply yet".
 */
function Status({ email }: { email: Email }) {
  const roles = Object.keys(email.mailboxIds).map((id) => mailboxById(email.acct, id)?.role)
  const kind = roles.includes('scheduled') ? 'scheduled' : roles.includes('snoozed') ? 'snoozed' : email.keywords.$remind ? 'remind' : null
  const [job, setJob] = useState<{ key: string, at: string } | null>(null)
  const [busy, setBusy] = useState(false)
  const key = `${email.acct}:${email.id}:${kind}`
  useEffect(() => {
    let gone = false
    setJob(null)
    // Hearth holds no timed work for a group mailbox.
    if (isGroup(email.acct)) return
    if (kind === 'scheduled') pendingSend(email.acct, email.id).then((j) => { if (!gone) setJob(j) }, () => undefined)
    else if (kind === 'snoozed') snoozeOf(email.acct, email.id).then((j) => { if (!gone) setJob(j ? { key: j.key, at: j.at } : null) }, () => undefined)
    return () => { gone = true }
    // Keyed by a string: the email object is replaced on every refresh.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key])
  if (!kind) return null
  const cancel = async () => {
    setBusy(true)
    try {
      await cancelScheduled(email.acct, email.id)
      await editDraft(email)
      await refreshAccount(email.acct)
    } catch (e) {
      showError(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }
  return (
    <div className={`mail-status ${kind}`}>
      <Icon name={kind === 'scheduled' ? 'scheduled' : kind === 'snoozed' ? 'snooze' : 'bell'} size={17} />
      {kind === 'scheduled' && <><span>{job ? `Sends ${whenText(new Date(job.at))}` : 'Scheduled'}</span>{job && <Button kind="ghost" busy={busy} onClick={() => void cancel()}>Cancel send</Button>}</>}
      {kind === 'snoozed' && <><span>{job ? `Snoozed until ${whenText(new Date(job.at))}` : 'Snoozed'}</span><Button kind="ghost" busy={busy} onClick={async () => {
        setBusy(true)
        await unsnooze(email.acct, job?.key ?? null, threadRefOf(email))
        setBusy(false)
      }}>Unsnooze</Button></>}
      {kind === 'remind' && <span>No reply yet</span>}
    </div>
  )
}

function fileIcon(type: string): IconName {
  if (type.startsWith('image/')) return 'image'
  if (type === 'application/pdf') return 'pdf'
  if (/sheet|excel|csv/.test(type)) return 'sheet'
  if (/presentation|powerpoint/.test(type)) return 'slides'
  if (/text|document|word/.test(type)) return 'doc'
  return 'file'
}

/**
 * Save all of a message's attachments into one folder of Files, copied on
 * the server. From someone else, in one's own mailbox (rules are run by
 * the watcher of one's own, never a group mailbox's), the folder dialog
 * also offers to save that sender's attachments there from now on.
 */
function SaveAll({ email, sender }: { email: Email, sender?: string }) {
  const [picking, setPicking] = useState(false)
  const [always, setAlways] = useState(false)
  const [busy, setBusy] = useState(false)
  const rule = sender && !isGroup(email.acct) ? sender : undefined
  const save = async (folder: string) => {
    setBusy(true)
    try {
      const paths = await saveAll(connOf(email.acct), email.id, folder, sharedOf(email.acct))
      if (rule && always) await putSaveRule(Number(connOf(email.acct)), rule, folder)
      const where = folder === '/' ? 'Files' : folder
      showSuccess(always && rule ? `Saved ${paths.length} files to ${where}; ${rule}'s will be saved there too` : `Saved ${paths.length} files to ${where}`)
    } catch (e) {
      handleError(e, email.acct)
    } finally {
      setBusy(false)
    }
  }
  return (
    <div className="mail-save-all">
      <Button icon="folderPlus" busy={busy} onClick={() => { setAlways(false); setPicking(true) }}>Save all to Files</Button>
      {picking && <FolderPicker title="Save all to Files" action="Save here" onClose={() => setPicking(false)}
        onPick={(f) => { setPicking(false); void save(f) }}
        extra={rule && <label className="mail-check mail-save-always"><input type="checkbox" checked={always} onChange={(e) => setAlways(e.target.checked)} /> Always save from {rule} here</label>} />}
    </div>
  )
}

/** A received attachment: open it, download it, or save it into Files. */
function Attachment({ part, acct }: { part: EmailBodyPart, acct: string }) {
  const [reading, setReading] = useState(false)
  // picking: the folder it is saved to is asked for; 'sign': to be signed there.
  const [picking, setPicking] = useState<'' | 'save' | 'sign'>('')
  const name = part.name || 'attachment'
  if (!part.blobId) return null
  const c = client(acct)
  const save = async (folder: string) => {
    try {
      const path = await saveToFiles(connOf(acct), part.blobId!, name, folder, sharedOf(acct))
      showSuccess(`Saved to ${path}`)
      // The PDF's own screen has Sign and Request signatures.
      if (picking === 'sign') navigate(`/pdf/${(await filesApi.stat(path)).id}`)
    } catch (e) {
      handleError(e, acct)
    }
  }
  return (
    <div className="mail-file">
      {reading && <DocumentView name={name} url={c.downloadUrl(part.blobId, name, part.type, true)} download={c.downloadUrl(part.blobId, name, part.type)} onClose={() => setReading(false)}
        onSign={currentBoot()?.pdf ? () => { setReading(false); setPicking('sign') } : undefined} />}
      <a className="mail-file-open" href={c.downloadUrl(part.blobId, name, part.type, true)} target="_blank" rel="noopener noreferrer"
        onClick={(e) => { if (isPDF(name, part.type)) { e.preventDefault(); setReading(true) } }}>
        <Icon name={fileIcon(part.type)} size={22} />
        <span className="mail-file-text"><span className="mail-file-name">{name}</span><span className="muted">{fileSize(part.size)}</span></span>
      </a>
      <a className="icon-btn" href={c.downloadUrl(part.blobId, name, part.type)} download={name} aria-label={`Download ${name}`} title="Download"><Icon name="download" size={18} /></a>
      <IconButton icon="folderPlus" label="Save to Files" onClick={() => setPicking('save')} />
      {picking && <FolderPicker title={picking === 'sign' ? 'Save to Files to sign' : 'Save to Files'} action="Save here" onClose={() => setPicking('')} onPick={(f) => { setPicking(''); void save(f) }} />}
    </div>
  )
}
