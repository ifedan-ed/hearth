// Adding or changing an item: its name and place (folder, or an
// organisation's collections), the fields of its type, the password with
// the generator and its strength, the authenticator key, web addresses
// with their match setting, custom fields, notes and favourite. Saving
// encrypts everything here; a replaced password goes into the history.
import { useEffect, useState } from 'react'
import { ApiError } from '../../api/client'
import { holdPage } from '../../lib/stale'
import { useLeaveGuard } from '../../ui/leave'
import { ask, Button, ErrorText, Field, IconButton, Switch, useAction } from '../../ui/ui'
import { BOOLEAN, CARD_FIELDS, CARD_LABELS, HIDDEN, IDENTITY_FIELDS, IDENTITY_LABELS, OTHER_LABELS, OTHER_SECRET, TEXT, TYPE_NAMES, URI_MATCHES, type FieldType, type Item, type UriMatch } from './bw/model'
import { parseTotp } from './bw/totp'
import type { Vault } from './bw/vault'
import { GeneratorDialog } from './Generator'
import { Strength } from './parts'

const question = 'Discard your changes to this item?'

// to is the address shown after the editor: the saved item's, or where
// Cancel leads. leaving is what its caller asks before it puts another
// screen in the editor's place.
export function ItemEditor({ vault: v, item: start, to, leaving }: {
  vault: Vault; item: Item; to: (saved: Item | null) => string; leaving: { current: () => Promise<boolean> | true }
}) {
  const [it, setIt] = useState<Item>(() => structuredClone(start))
  const [first] = useState(() => JSON.stringify(start))
  const dirty = JSON.stringify(it) !== first
  const leave = useLeaveGuard(dirty, to(null), question)
  useEffect(() => (dirty ? holdPage(() => true, true) : undefined), [dirty])
  useEffect(() => {
    leaving.current = () => !dirty || ask(question, 'Discard')
    return () => { leaving.current = () => true }
  }, [dirty])
  const [showPw, setShowPw] = useState(false)
  const [gen, setGen] = useState(false)
  const set = (patch: Partial<Item>) => setIt((x) => ({ ...x, ...patch }))
  const setLogin = (patch: Partial<NonNullable<Item['login']>>) => setIt((x) => ({ ...x, login: { ...x.login!, ...patch } }))
  const save = useAction(async () => {
    try {
      leave.go(to(await v.save(it)))
    } catch (e) {
      // Changed by another person or app since it was opened (Vaultwarden's
      // words): a second Save goes over that, as the person then knows.
      if (!(e instanceof Error) || !/out of date/.test(e.message)) throw e
      const now = v.items.find((x) => x.id === it.id)
      if (now) set({ keyStr: now.keyStr, src: now.src, history: now.history, revisionDate: now.revisionDate })
      throw new ApiError(409, 'changed', 'This item was changed meanwhile. Save again to keep yours, or Cancel to see it.')
    }
  })
  const orgColls = v.collections.filter((c) => c.orgId === it.orgId && !c.readOnly)
  const totpBad = !!it.login?.totp.trim() && !parseTotp(it.login.totp)
  const valid = it.name.trim() && (!it.orgId || it.collectionIds.length > 0) && !totpBad

  return (
    <>
    <form className="pw-editor" aria-label={start.id ? `Edit ${start.name}` : `New ${TYPE_NAMES[it.type].toLowerCase()}`}
      onSubmit={(e) => { e.preventDefault(); if (valid) void save.run() }}>
      <header className="pw-editor-head">
        <h2>{start.id ? `Edit ${TYPE_NAMES[it.type].toLowerCase()}` : `New ${TYPE_NAMES[it.type].toLowerCase()}`}</h2>
        <label className="pw-fav-toggle">
          <Switch checked={it.favorite} onChange={(f) => set({ favorite: f })} label="Favourite" />
          <span>Favourite</span>
        </label>
      </header>

      <fieldset className="pw-fieldset">
        <Field label="Name" value={it.name} onChange={(e) => set({ name: e.target.value })} autoFocus={!start.id} required maxLength={1000} />
        {it.orgId ? (
          <div className="field">
            <span className="field-label">Collections</span>
            <div className="pw-checks-inline">
              {orgColls.map((c) => (
                <label key={c.id} className="check-row">
                  <input type="checkbox" checked={it.collectionIds.includes(c.id)}
                    onChange={(e) => set({ collectionIds: e.target.checked ? [...it.collectionIds, c.id] : it.collectionIds.filter((x) => x !== c.id) })} />
                  {c.name}
                </label>
              ))}
            </div>
          </div>
        ) : (
          <div className="field">
            <label htmlFor="pw-folder">Folder</label>
            <select id="pw-folder" value={it.folderId ?? ''} onChange={(e) => set({ folderId: e.target.value || null })}>
              <option value="">No folder</option>
              {v.folders.map((f) => <option key={f.id} value={f.id}>{f.name}</option>)}
            </select>
          </div>
        )}
      </fieldset>

      {it.login && (
        <fieldset className="pw-fieldset">
          <legend>Login</legend>
          <Field label="User name" value={it.login.username} onChange={(e) => setLogin({ username: e.target.value })} autoComplete="off" />
          <div className="field">
            <label htmlFor="pw-password">Password</label>
            <div className="pw-input-row">
              <input id="pw-password" type={showPw ? 'text' : 'password'} className="mono" value={it.login.password} autoComplete="new-password"
                onChange={(e) => setLogin({ password: e.target.value })} />
              <IconButton type="button" icon={showPw ? 'eyeOff' : 'eye'} label={showPw ? 'Hide password' : 'Show password'} onClick={() => setShowPw(!showPw)} />
              <IconButton type="button" icon="dice" label="Generate a password" onClick={() => setGen(true)} />
            </div>
            <Strength password={it.login.password} />
          </div>
          <Field label="Authenticator key (TOTP)" value={it.login.totp} onChange={(e) => setLogin({ totp: e.target.value })} autoComplete="off" spellCheck={false}
            error={totpBad ? 'Not an authenticator key or otpauth:// address' : undefined} />
          <div className="field">
            <span className="field-label">Websites</span>
            {it.login.uris.map((u, i) => (
              <div key={i} className="pw-input-row">
                <input aria-label={`Website ${i + 1}`} value={u.uri} placeholder="https://" inputMode="url" spellCheck={false}
                  onChange={(e) => setLogin({ uris: it.login!.uris.map((x, j) => (j === i ? { ...x, uri: e.target.value } : x)) })} />
                <select aria-label={`Match for website ${i + 1}`} value={u.match === null ? '' : String(u.match)}
                  onChange={(e) => setLogin({ uris: it.login!.uris.map((x, j) => (j === i ? { ...x, match: (e.target.value === '' ? null : Number(e.target.value)) as UriMatch } : x)) })}>
                  {URI_MATCHES.map((m) => <option key={String(m.value)} value={m.value === null ? '' : String(m.value)}>{m.label}</option>)}
                </select>
                <IconButton type="button" icon="x" label={`Remove website ${i + 1}`} onClick={() => setLogin({ uris: it.login!.uris.filter((_, j) => j !== i) })} />
              </div>
            ))}
            <Button type="button" kind="ghost" icon="plus" onClick={() => setLogin({ uris: [...it.login!.uris, { uri: '', match: null }] })}>Add website</Button>
          </div>
        </fieldset>
      )}

      {it.card && (
        <fieldset className="pw-fieldset">
          <legend>Card</legend>
          <div className="field-pair">
            {CARD_FIELDS.map((k) => (
              <Field key={k} label={CARD_LABELS[k]} value={it.card![k]} autoComplete="off" inputMode={k === 'number' || k === 'code' || k.startsWith('exp') ? 'numeric' : undefined}
                type={k === 'code' ? 'password' : 'text'} onChange={(e) => set({ card: { ...it.card!, [k]: e.target.value } })} />
            ))}
          </div>
        </fieldset>
      )}

      {it.identity && (
        <fieldset className="pw-fieldset">
          <legend>Identity</legend>
          <div className="field-pair">
            {IDENTITY_FIELDS.map((k) => (
              <Field key={k} label={IDENTITY_LABELS[k]} value={it.identity![k]} autoComplete="off" onChange={(e) => set({ identity: { ...it.identity!, [k]: e.target.value } })} />
            ))}
          </div>
        </fieldset>
      )}

      {it.other && (
        <fieldset className="pw-fieldset">
          <legend>{TYPE_NAMES[it.type]}</legend>
          <div className="field-pair">
            {Object.entries(OTHER_LABELS[it.type]).map(([k, label]) => (
              // A private key has several lines, which an input would drop.
              k === 'privateKey' ? null : <Field key={k} label={label} value={it.other![k]} autoComplete="off" type={OTHER_SECRET.has(k) ? 'password' : 'text'}
                onChange={(e) => set({ other: { ...it.other!, [k]: e.target.value } })} />
            ))}
          </div>
        </fieldset>
      )}

      <fieldset className="pw-fieldset">
        <legend>Custom fields</legend>
        {it.fields.map((f, i) => (
          <div key={i} className="pw-custom">
            <input aria-label={`Field ${i + 1} name`} placeholder="Name" value={f.name} onChange={(e) => set({ fields: it.fields.map((x, j) => (j === i ? { ...x, name: e.target.value } : x)) })} />
            {f.type === BOOLEAN ? (
              <label className="check-row"><input type="checkbox" checked={f.value === 'true'} aria-label={`Field ${i + 1} value`}
                onChange={(e) => set({ fields: it.fields.map((x, j) => (j === i ? { ...x, value: String(e.target.checked) } : x)) })} /> Yes</label>
            ) : (
              <input aria-label={`Field ${i + 1} value`} placeholder="Value" type={f.type === HIDDEN ? 'password' : 'text'} value={f.value} autoComplete="off"
                onChange={(e) => set({ fields: it.fields.map((x, j) => (j === i ? { ...x, value: e.target.value } : x)) })} />
            )}
            <select aria-label={`Field ${i + 1} kind`} value={f.type} onChange={(e) => set({ fields: it.fields.map((x, j) => (j === i ? { ...x, type: Number(e.target.value) as FieldType } : x)) })}>
              <option value={TEXT}>Text</option>
              <option value={HIDDEN}>Hidden</option>
              <option value={BOOLEAN}>Yes or no</option>
            </select>
            <IconButton type="button" icon="x" label={`Remove field ${i + 1}`} onClick={() => set({ fields: it.fields.filter((_, j) => j !== i) })} />
          </div>
        ))}
        <Button type="button" kind="ghost" icon="plus" onClick={() => set({ fields: [...it.fields, { name: '', value: '', type: TEXT, linkedId: null }] })}>Add field</Button>
      </fieldset>

      <fieldset className="pw-fieldset">
        <div className="field">
          <label htmlFor="pw-notes">Notes</label>
          <textarea id="pw-notes" rows={it.type === 2 ? 10 : 4} value={it.notes} onChange={(e) => set({ notes: e.target.value })} />
        </div>
      </fieldset>

      <ErrorText error={save.error} />
      <div className="pw-editor-foot">
        <Button type="button" onClick={() => void leave.cancel()}>Cancel</Button>
        <Button kind="primary" type="submit" busy={save.busy} disabled={!valid}>Save</Button>
      </div>
    </form>
    {/* Outside the form: Enter in the generator must not save the item. */}
    {gen && <GeneratorDialog onClose={() => setGen(false)} onUse={(p) => { setLogin({ password: p }); setShowPw(true); setGen(false) }} />}
    </>
  )
}
