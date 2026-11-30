// The fields of a storage kind's form, drawn from the list the server
// gives (internal/storage/external.Kind): External storage, the server's
// backup target and personal backups all use it, so a new kind or field
// needs no change on the web.
import { Field } from './ui'

// default: what a missing value means (S3's HTTPS: on), drawn so.
export type KindParam = { name: string; label: string; type: string; required: boolean; secret: boolean; default?: string }
export type Kind = { name: string; label: string; params: KindParam[]; oauth: boolean }

// Params never typed in: filled by a provider's consent, or not offered
// where the form is used.
const notTyped = new Set(['refresh_token'])

export function KindFields({ kind, values, onChange, storedSecrets, idPrefix, hide = [] }: {
  kind: Kind | undefined
  values: Record<string, string>
  onChange: (v: Record<string, string>) => void
  // Names of secrets already stored: their fields show "Unchanged" and are
  // not required.
  storedSecrets: string[]
  idPrefix: string
  hide?: string[]
}) {
  const set = (name: string, v: string) => onChange({ ...values, [name]: v })
  return (
    <>
      {kind?.params.filter((p) => !notTyped.has(p.name) && !hide.includes(p.name)).map((p) => p.type === 'bool' ? (
        <label key={p.name} className="check-row">
          <input type="checkbox" checked={(values[p.name] || p.default) === 'true'} onChange={(e) => set(p.name, String(e.target.checked))} />
          {p.label}
        </label>
      ) : p.type === 'longtext' ? (
        <div className="field" key={p.name}>
          <label htmlFor={idPrefix + p.name}>{p.label}</label>
          <textarea id={idPrefix + p.name} rows={4} spellCheck={false} value={values[p.name] ?? ''}
            placeholder={storedSecrets.includes(p.name) ? 'Unchanged' : ''} onChange={(e) => set(p.name, e.target.value)} />
        </div>
      ) : (
        <Field key={p.name} id={idPrefix + p.name} label={p.label} required={p.required && !(p.secret && storedSecrets.includes(p.name))}
          type={p.type === 'password' ? 'password' : p.type === 'number' ? 'number' : 'text'} autoComplete="off" spellCheck={false}
          placeholder={p.secret && storedSecrets.includes(p.name) ? 'Unchanged' : ''}
          value={values[p.name] ?? ''} onChange={(e) => set(p.name, e.target.value)} />
      ))}
    </>
  )
}

// splitValues turns the form's values into what the server takes: plain
// params, and secrets only when typed (left out, the stored one is kept).
export function splitValues(kind: Kind | undefined, values: Record<string, string>, skip: string[] = []) {
  const params: Record<string, string> = {}
  const secret: Record<string, string> = {}
  for (const p of kind?.params ?? []) {
    const v = values[p.name] ?? ''
    if (notTyped.has(p.name) || skip.includes(p.name)) continue
    if (p.secret) { if (v) secret[p.name] = v } else if (v !== '') params[p.name] = v
  }
  return { params, secret }
}
