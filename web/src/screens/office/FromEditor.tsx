// What the editor asks of Hearth's page about people and copies: whom to
// offer after an @ in a comment, whom a posted comment names, the address
// of a bookmark or a range, and where a copy it saved goes. The engine
// makes a copy beside the document and says nothing of it here, so
// Hearth's server does (internal/office copies.go). The engine's own words
// for all this are in its WOPI page (editor-wopi.ejs). Loaded with the
// editor, for a signed-in person only (Frame.tsx).
import { lazy, Suspense, useEffect, useRef, useState } from 'react'
import { on, onCatchUp } from '../../lib/events'
import { Button, Dialog, toast } from '../../ui/ui'
import { filesApi, reached } from '../files/fapi'
import { join, parent } from '../files/paths'
import { folderWords, uniqueName } from '../files/names'
import { officeApi, type Mentioned, type OfficeSession } from './api'
import { linkTo, type Place } from './place'

const PickFolder = lazy(() => import('../files/PickFolder').then((m) => ({ default: m.PickFolder })))

type Copy = { id: number; session: string; path: string; name: string }

export function FromEditor({ editor, post, session, onShare }: {
  editor: () => Window | null | undefined
  post: (id: string, values?: Record<string, unknown>) => void
  session: OfficeSession
  onShare?: () => void
}) {
  // People a comment named who cannot open the document.
  const [refused, setRefused] = useState<Mentioned | null>(null)
  // The copies whose folder is still to be chosen, one at a time.
  const [copies, setCopies] = useState<Copy[]>([])
  // Why a copy could not go to the folder chosen, and that it is on its way.
  const [error, setError] = useState<unknown>(null)
  const moving = useRef(false)
  // The editor's window as it is now, for the one listener.
  const now = useRef({ editor, post })
  now.current = { editor, post }

  useEffect(() => {
    const file = session.fileId
    const people = async (values: Record<string, unknown>) => {
      const { c, search, from } = values
      // Pictures of people it shows are its own (their initials).
      if (c === 'info') return
      // The editor asks nothing more until it is answered. The first page
      // is all there is.
      let users: unknown[] = []
      if (c === 'mention' && !from) {
        const found = await officeApi.people(file, String(search ?? '')).catch(() => ({ people: [] }))
        users = found.people.map((p) => ({ name: p.name, email: p.address, hasAccess: p.hasAccess }))
      }
      now.current.post('Action_SetUsers', { c, users, isPaginated: true })
    }
    const mention = async (values: Record<string, unknown>) => {
      const emails = values.emails
      if (!Array.isArray(emails) || !emails.length) return
      try {
        const r = await officeApi.mention(file, emails.map(String), String(values.actionId ?? ''))
        if (r.noAccess.length) setRefused(r)
      } catch (e) {
        toast(e instanceof Error ? e.message : 'Nobody was told of the comment')
      }
    }
    const onMessage = (e: MessageEvent) => {
      if (e.origin !== session.engineOrigin || e.source !== now.current.editor() || typeof e.data !== 'string') return
      let m: { MessageId?: string; Values?: Record<string, unknown> }
      try {
        m = JSON.parse(e.data)
      } catch {
        return
      }
      const values = m.Values ?? {}
      if (m.MessageId === 'UI_RequestUsers') void people(values)
      if (m.MessageId === 'UI_SendNotify') void mention(values)
      if (m.MessageId === 'UI_MakeActionLink') {
        const place = (values.config as { action?: Place } | undefined)?.action
        if (place) now.current.post('Action_SetActionLink', { url: linkTo(file, place) })
      }
    }
    addEventListener('message', onMessage)
    const token = session.fields.access_token
    // One copy may be told and asked for.
    const seen = new Set<number>()
    const made = (c?: Copy) => {
      if (!c || seen.has(c.id) || !token.endsWith(c.session)) return
      seen.add(c.id)
      setCopies((all) => [...all, c])
    }
    const off = on('files.copy', made)
    // A copy made while the event stream was down was never told of.
    const offBack = onCatchUp(() => void officeApi.lastCopy(token.slice(-12)).then((r) => made(r.copy), () => {}))
    return () => {
      removeEventListener('message', onMessage)
      off()
      offBack()
    }
  }, [session])

  const copy = copies[0]
  const placed = (folder: string, name: string) => {
    toast(`${name} saved in ${folderWords(folder)}`)
    setCopies((all) => all.slice(1))
    setError(null)
    post('Grab_Focus')
  }
  const stay = () => placed(parent(copy.path), copy.path.slice(copy.path.lastIndexOf('/') + 1))
  const place = async (folder: string) => {
    if (moving.current) return
    if (folder === parent(copy.path)) return stay()
    moving.current = true
    try {
      const name = uniqueName(copy.name, (await filesApi.list(folder)).children.map((i) => i.name))
      await filesApi.move(copy.path, join(folder, name))
      placed(folder, name)
    } catch (e) {
      // The chooser stays, for another folder.
      setError(reached(e))
    } finally {
      moving.current = false
    }
  }

  const done = () => {
    setRefused(null)
    post('Grab_Focus')
  }
  return (
    <>
      {copy && (
        <Suspense fallback={null}>
          <PickFolder key={copy.path} title={`Save ${copy.name} in`} action="Save here" start={parent(copy.path)} onClose={stay} onPick={(f) => void place(f)} failed={error} />
        </Suspense>
      )}
      <Dialog open={!!refused} title="Not told of your comment" onClose={done}>
        <p>{refused?.noAccess.join(', ')} cannot open this document.</p>
        <div className="actions">
          <Button kind="ghost" onClick={done}>Close</Button>
          {refused?.canShare && onShare && <Button kind="primary" icon="share" onClick={() => { setRefused(null); onShare() }}>Share</Button>}
        </div>
      </Dialog>
    </>
  )
}
