// One item, read: every field with reveal and copy, the live one-time
// code, web addresses that open, custom fields, notes, attachments, the
// password history, and what can be done with it (edit, favourite, move,
// share into an organisation, trash, restore, delete for good).
import { useRef, useState } from 'react'
import { DocumentView, isPDF } from '../files/DocumentView'
import { navigate } from '../../lib/router'
import { Icon } from '../../ui/icons'
import { RowMenu, type MenuAction } from '../../ui/rowmenu'
import { ask, Button, Dialog, ErrorText, IconButton, toast, useAction } from '../../ui/ui'
import { BOOLEAN, CARD_FIELDS, CARD_LABELS, HIDDEN, IDENTITY_FIELDS, IDENTITY_LABELS, OTHER_LABELS, OTHER_SECRET, TYPE_NAMES, type Item } from './bw/model'
import type { Vault } from './bw/vault'
import { ItemPicture, TotpRow, ValueRow } from './parts'

const SECRET_IDENTITY = new Set(['ssn', 'passportNumber', 'licenseNumber'])

// A web address the browser may open: only http(s); anything else
// (javascript:, data:) is shown as text.
function openable(uri: string): string | undefined {
  const u = /^[a-z][a-z0-9+.-]*:/i.test(uri) ? uri : `https://${uri}`
  return /^https?:\/\//i.test(u) ? u : undefined
}

// Whether an item opens for editing: the editor shows every secret of it,
// and the trash is not changed.
export const mayEdit = (it: Item) => it.edit && it.viewPassword && !it.deletedDate

// A secret of an item shared without its passwords.
function HeldBack({ label }: { label: string }) {
  return <div className="pw-row"><div className="pw-row-main"><div className="pw-row-label">{label}</div><div className="pw-row-value muted">Hidden by the organisation</div></div></div>
}

export function ItemView({ vault: v, item: it, onEdit, onClose }: { vault: Vault; item: Item; onEdit: () => void; onClose: () => void }) {
  const [menu, setMenu] = useState<{ x: number; y: number } | null>(null)
  const [moving, setMoving] = useState<'folder' | 'org' | null>(null)
  const [history, setHistory] = useState(false)
  const act = useAction(async (f: () => Promise<unknown>) => f())
  const folder = v.folders.find((f) => f.id === it.folderId)
  const org = v.orgs.find((o) => o.id === it.orgId)
  const colls = v.collections.filter((c) => it.collectionIds.includes(c.id))
  const where = org ? `${org.name}${colls.length ? ' › ' + colls.map((c) => c.name).join(', ') : ''}` : folder?.name ?? ''
  const deleted = !!it.deletedDate

  const actions: MenuAction[] = deleted ? [
    { label: 'Restore', icon: 'restore', run: () => void act.run(async () => { await v.restore(it); toast('Restored') }) },
    { label: 'Delete for good', icon: 'trash', danger: true, run: () => void act.run(async () => {
      if (!(await ask(`"${it.name}" is deleted for good, with its attachments.`, 'Delete for good'))) return
      await v.purge(it)
      onClose()
    }) },
  ] : [
    { label: 'Move to folder', icon: 'folder', run: () => setMoving('folder'), hidden: !!it.orgId },
    { label: 'Move to organisation', icon: 'users', run: () => setMoving('org'), hidden: !!it.orgId || v.orgs.length === 0 || !it.edit },
    { label: 'Collections', icon: 'folderInput', run: () => setMoving('org'), hidden: !it.orgId || !it.edit },
    'sep',
    { label: 'Move to trash', icon: 'trash', danger: true, hidden: !it.edit, run: () => void act.run(async () => {
      await v.trash(it)
      toast('Moved to trash')
      onClose()
    }) },
  ]

  return (
    <article className="pw-item-view" aria-label={it.name}>
      <header className="pw-view-head">
        <span className="only-phone"><IconButton icon="back" label="Back to the list" onClick={onClose} /></span>
        <ItemPicture item={it} size={48} />
        <div className="pw-view-titles">
          <h2>{it.name}</h2>
          <p className="muted">{TYPE_NAMES[it.type]}{where ? ` · ${where}` : ''}</p>
        </div>
        <div className="pw-view-actions">
          {!deleted && (
            <IconButton icon="star" label={it.favorite ? 'Remove from favourites' : 'Add to favourites'} aria-pressed={it.favorite}
              className={`icon-btn${it.favorite ? ' pw-on' : ''}`} onClick={() => void act.run(() => v.setFavourite(it, !it.favorite))} />
          )}
          {mayEdit(it) && <Button icon="pencil" onClick={onEdit}>Edit</Button>}
          {deleted && <Button icon="restore" onClick={() => void act.run(() => v.restore(it))}>Restore</Button>}
          <IconButton icon="more" label="More" onClick={(e) => {
            const b = (e.currentTarget as HTMLElement).getBoundingClientRect()
            setMenu({ x: b.right, y: b.bottom })
          }} />
          <span className="pw-desk"><IconButton icon="x" label="Close" onClick={onClose} /></span>
        </div>
      </header>
      <ErrorText error={act.error} />
      {deleted && <p className="pw-warn" role="status"><Icon name="trash" size={16} /> In the trash</p>}

      {it.login && (
        <section className="pw-section">
          <ValueRow label="User name" value={it.login.username} />
          {it.viewPassword
            ? <ValueRow label="Password" value={it.login.password} secret extra={it.history.length > 0 && <IconButton icon="history" label="Password history" onClick={() => setHistory(true)} />} />
            : it.login.password && <HeldBack label="Password" />}
          {it.login.totp && it.viewPassword && <TotpRow secret={it.login.totp} />}
        </section>
      )}
      {it.login && it.login.uris.length > 0 && (
        <section className="pw-section">
          {it.login.uris.map((u, i) => <ValueRow key={i} label={it.login!.uris.length > 1 ? `Website ${i + 1}` : 'Website'} value={u.uri} href={openable(u.uri)} />)}
        </section>
      )}
      {it.card && (
        <section className="pw-section">
          {CARD_FIELDS.map((k) => <ValueRow key={k} label={CARD_LABELS[k]} value={it.card![k]} secret={k === 'number' || k === 'code'} mono={k === 'number'} />)}
        </section>
      )}
      {it.identity && (
        <section className="pw-section">
          {IDENTITY_FIELDS.map((k) => <ValueRow key={k} label={IDENTITY_LABELS[k]} value={it.identity![k]} secret={SECRET_IDENTITY.has(k)} />)}
        </section>
      )}
      {it.other && (
        <section className="pw-section">
          {Object.entries(OTHER_LABELS[it.type]).map(([k, label]) => <ValueRow key={k} label={label} value={it.other![k]} secret={OTHER_SECRET.has(k)} />)}
        </section>
      )}
      {it.fields.length > 0 && (
        <section className="pw-section">
          <h3>Custom fields</h3>
          {it.fields.map((f, i) => (f.type === HIDDEN && !it.viewPassword
            ? f.value && <HeldBack key={i} label={f.name || 'Field'} />
            : <ValueRow key={i} label={f.name || 'Field'} value={f.type === BOOLEAN ? (f.value === 'true' ? 'Yes' : 'No') : f.value} secret={f.type === HIDDEN} />
          ))}
        </section>
      )}
      {it.notes && (
        <section className="pw-section">
          <h3>Notes</h3>
          <div className="pw-notes">{it.notes}</div>
        </section>
      )}
      <Attachments vault={v} item={it} />
      <footer className="pw-meta muted">
        <span>Changed {new Date(it.revisionDate).toLocaleString()}</span>
        {it.creationDate && <span>Created {new Date(it.creationDate).toLocaleString()}</span>}
        {it.login?.passwordRevisionDate && <span>Password changed {new Date(it.login.passwordRevisionDate).toLocaleString()}</span>}
        {deleted && <span>Deleted {new Date(it.deletedDate!).toLocaleString()}</span>}
      </footer>

      {menu && <RowMenu at={menu} actions={actions} close={() => setMenu(null)} />}
      <Dialog open={history} title="Password history" onClose={() => setHistory(false)}>
        <div className="pw-history">
          {it.history.map((h, i) => (
            <div key={i} className="pw-history-row">
              <ValueRow label={new Date(h.lastUsedDate).toLocaleString()} value={h.password} secret />
            </div>
          ))}
        </div>
      </Dialog>
      <Dialog open={moving === 'folder'} title="Move to folder" onClose={() => setMoving(null)}>
        {moving === 'folder' && <MoveFolder vault={v} item={it} close={() => setMoving(null)} />}
      </Dialog>
      <Dialog open={moving === 'org'} title={it.orgId ? 'Collections' : 'Move to organisation'} onClose={() => setMoving(null)}>
        {moving === 'org' && <MoveOrg vault={v} item={it} close={() => setMoving(null)} />}
      </Dialog>
    </article>
  )
}

function MoveFolder({ vault: v, item: it, close }: { vault: Vault; item: Item; close: () => void }) {
  const [to, setTo] = useState(it.folderId ?? '')
  const act = useAction(async () => {
    await v.move(it, to || null)
    close()
  })
  return (
    <form className="stack" onSubmit={(e) => { e.preventDefault(); void act.run() }}>
      <div className="field">
        <label htmlFor="pw-move-folder">Folder</label>
        <select id="pw-move-folder" value={to} onChange={(e) => setTo(e.target.value)}>
          <option value="">No folder</option>
          {v.folders.map((f) => <option key={f.id} value={f.id}>{f.name}</option>)}
        </select>
      </div>
      <ErrorText error={act.error} />
      <div className="actions"><Button type="button" onClick={close}>Cancel</Button><Button kind="primary" type="submit" busy={act.busy}>Move</Button></div>
    </form>
  )
}

// MoveOrg moves a personal item into an organisation (encrypted again
// with its key), or changes an organisation item's collections.
function MoveOrg({ vault: v, item: it, close }: { vault: Vault; item: Item; close: () => void }) {
  const [orgId, setOrgId] = useState(it.orgId ?? v.orgs[0]?.id ?? '')
  const [picked, setPicked] = useState<string[]>(it.collectionIds)
  const colls = v.collections.filter((c) => c.orgId === orgId && !c.readOnly)
  const act = useAction(async () => {
    if (it.orgId) await v.save({ ...it, collectionIds: picked })
    else await v.share(it, orgId, picked)
    close()
    if (!it.orgId) navigate(`/passwords/collection/${picked[0]}/item/${it.id}`, true)
  })
  return (
    <form className="stack" onSubmit={(e) => { e.preventDefault(); if (picked.length) void act.run() }}>
      {!it.orgId && (
        <div className="field">
          <label htmlFor="pw-move-org">Organisation</label>
          <select id="pw-move-org" value={orgId} onChange={(e) => { setOrgId(e.target.value); setPicked([]) }}>
            {v.orgs.map((o) => <option key={o.id} value={o.id}>{o.name}</option>)}
          </select>
        </div>
      )}
      <fieldset className="pw-checks">
        <legend>Collections</legend>
        {colls.map((c) => (
          <label key={c.id} className="check-row">
            <input type="checkbox" checked={picked.includes(c.id)} onChange={(e) => setPicked(e.target.checked ? [...picked, c.id] : picked.filter((x) => x !== c.id))} />
            {c.name}
          </label>
        ))}
      </fieldset>
      <ErrorText error={act.error} />
      <div className="actions"><Button type="button" onClick={close}>Cancel</Button><Button kind="primary" type="submit" busy={act.busy} disabled={!picked.length}>{it.orgId ? 'Save' : 'Move'}</Button></div>
    </form>
  )
}

function Attachments({ vault: v, item: it }: { vault: Vault; item: Item }) {
  const [pdf, setPdf] = useState<{ name: string; data: Uint8Array } | null>(null)
  const act = useAction(async (f: () => Promise<unknown>) => f())
  const input = useRef<HTMLInputElement>(null)
  if (!it.attachments.length && (!it.edit || it.deletedDate)) return null
  return (
    <section className="pw-section">
      <h3>Attachments</h3>
      {pdf && <DocumentView {...pdf} onClose={() => setPdf(null)} />}
      {it.attachments.map((a) => (
        <div key={a.id} className="pw-row">
          <div className="pw-row-main">
            {isPDF(a.fileName, '') ? <button type="button" className="link" onClick={() => void act.run(async () => {
              const blob = await v.download(it, a.id)
              setPdf({ name: a.fileName, data: new Uint8Array(await blob.arrayBuffer()) })
            })}>{a.fileName}</button> : <div className="pw-row-value">{a.fileName}</div>}
            <div className="pw-row-label">{a.sizeName}</div>
          </div>
          <div className="pw-row-actions">
            <IconButton icon="download" label={`Download ${a.fileName}`} onClick={() => void act.run(async () => {
              const blob = await v.download(it, a.id)
              const url = URL.createObjectURL(blob)
              const link = document.createElement('a')
              link.href = url
              link.download = a.fileName
              link.click()
              setTimeout(() => URL.revokeObjectURL(url), 1000)
            })} />
            {it.edit && !it.deletedDate && (
              <IconButton icon="trash" label={`Delete ${a.fileName}`} onClick={() => void act.run(async () => {
                if (await ask(`"${a.fileName}" is deleted for good.`, 'Delete attachment')) await v.detach(it, a.id)
              })} />
            )}
          </div>
        </div>
      ))}
      {it.edit && !it.deletedDate && (
        <>
          <input ref={input} type="file" hidden onChange={(e) => {
            const f = e.target.files?.[0]
            e.target.value = ''
            if (f) void act.run(() => v.attach(it, f))
          }} />
          <Button icon="paperclip" busy={act.busy} onClick={() => input.current?.click()}>Attach a file</Button>
        </>
      )}
      <ErrorText error={act.error} />
    </section>
  )
}

