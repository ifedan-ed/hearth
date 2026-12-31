// Limits: the one place an admin changes what Hearth Mail lets people
// send (internal/mailadmin limits.go). The values are read live from the
// server; one it does not answer as a plain number is left empty with
// "Unavailable" and is not written unless the admin fills it in. Ranges
// are checked by the server side, whose refusal names the field. Under
// them, how long deleted mail is kept.
import { useEffect, useState, type FormEvent } from 'react'
import { api, type Schemas } from '../../../api/client'
import { useData } from '../../../lib/data'
import { Button, ErrorText, Field, Loading, toast, useAction } from '../../../ui/ui'
import { NotNow } from '../../../ui/waiting'
import { KeepDeleted } from './DeletedMail'

type Limits = Schemas['MailLimits']
type Change = Schemas['MailLimitsChange']
type Key = keyof Change

const FIELDS: { key: Key; label: string; step: number | 'any' }[] = [
  { key: 'dailyRecipients', label: 'Recipients a day', step: 1 },
  { key: 'recipientsPerMessage', label: 'Recipients per message', step: 1 },
  { key: 'attachmentMb', label: 'Largest attachment (MB)', step: 'any' },
  { key: 'messagesPerConnection', label: 'Messages per SMTP connection', step: 1 },
]

// What each field holds as typed: "" is unavailable (or cleared) and
// not sent.
type Form = Record<Key, string>

const formOf = (l: Limits): Form => Object.fromEntries(FIELDS.map((f) => [f.key, l[f.key] == null ? '' : String(l[f.key])])) as Form

export function Limits() {
  const { data, error, reload } = useData(() => api<Limits>('GET', '/admin/mail/limits'))
  const [f, setF] = useState<Form | null>(null)
  useEffect(() => { if (data) setF(formOf(data)) }, [data])
  const save = useAction(async (e: FormEvent) => {
    e.preventDefault()
    const body: Change = {}
    for (const { key } of FIELDS) if (f![key].trim() !== '') body[key] = Number(f![key])
    await api('PUT', '/admin/mail/limits', body)
    await reload()
    toast('Saved')
  })
  if (error) return <NotNow error={error} retry={reload} />
  if (!data || !f) return <Loading />
  return (
    <div className="stack">
    <form className="stack mailadm-limits" onSubmit={(e) => void save.run(e)}>
      <div className="field-pair">
        {FIELDS.map(({ key, label, step }) => (
          <Field key={key} label={label} type="number" inputMode={step === 'any' ? 'decimal' : 'numeric'} step={step} min={0}
            placeholder={data[key] == null ? 'Unavailable' : undefined} value={f[key]}
            onChange={(e) => setF({ ...f, [key]: e.target.value })} />
        ))}
      </div>
      <ErrorText error={save.error} />
      <div className="actions"><Button kind="primary" type="submit" busy={save.busy}>Save</Button></div>
    </form>
    <KeepDeleted />
    </div>
  )
}
