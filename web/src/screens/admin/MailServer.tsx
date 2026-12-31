// Administration, Mail server: the outgoing mail Hearth sends itself
// (invitations, sign-in codes, shares by mail, reminders, the weekly
// summary), as the deployment set it. Read-only here: each part is one
// environment variable Hearth reads when it starts (MAIL_*, however the
// deployment sets them: a .env file, the compose file, a Kubernetes
// secret), the password the contents of the file MAIL_SMTP_PASSWORD_FILE
// names (docs/decisions.md, "Mail server settings stay with the
// deployment"). "Set in" says exactly that and nothing about any one
// deployment's tooling. A test message shows the server's
// own answer. The other mail admin (new members' mailboxes, the mail
// policy) is linked from here so it is all in one place.
import { useEffect, useState, type FormEvent } from 'react'
import { api, type Schemas } from '../../api/client'
import { useData } from '../../lib/data'
import { Link } from '../../lib/router'
import { useUsable } from '../../lib/usable'
import { Badge, Button, ErrorText, Field, useAction } from '../../ui/ui'
import { Waiting } from '../../ui/waiting'
import '../settings/settings.css'
import './system.css'

type View = Schemas['MailServerOutputBody']
type Answer = Schemas['MailTestAnswer']

const TLS: Record<string, string> = { tls: 'TLS', starttls: 'STARTTLS', none: 'None' }

export function MailServer() {
  const { data, error, reload } = useData(() => api<View>('GET', '/admin/mail-server'))
  useUsable(data !== null || error !== null)
  if (!data) return <Waiting error={error} retry={reload} />
  const s = data.settings
  return (
    <div className="stack">
      <section className="card sys-card" aria-label="Outgoing mail">
        <div className="card-head">
          <h2 className="sys-title">Outgoing mail</h2>
          <Badge tone={data.configured ? 'ok' : 'warn'}>{data.configured ? 'On' : 'Off'}</Badge>
        </div>
        {s && (
          <>
            <Setting label="Server" value={`${s.host}:${s.port}`} name="MAIL_SMTP_HOST, MAIL_SMTP_PORT" />
            <Setting label="Encryption" value={TLS[s.tls] ?? s.tls} name="MAIL_SMTP_TLS" />
            <Setting label="User" value={s.username || 'None'} name="MAIL_SMTP_USERNAME" />
            <Setting label="Password" value={s.password ? 'Set' : 'None'} name="MAIL_SMTP_PASSWORD_FILE" />
            <Setting label="From" value={s.fromName ? `${s.fromName} <${s.from}>` : s.from} name="MAIL_FROM, MAIL_FROM_NAME" />
          </>
        )}
        {!s && <Setting label="Server settings" value="MAIL_SMTP_HOST, MAIL_FROM" />}
        <Setting label="Set in" value={setIn(!!s?.password)} />
      </section>
      {data.configured && <TestMail to={data.to} />}
      <section className="card sys-card" aria-label="More mail settings">
        <h2 className="sys-title">Mail</h2>
        <ul className="plain-list sys-list">
          <li><Link href="/admin/mailboxes">Mailboxes</Link></li>
          <li><Link href="/admin/security">Mail policy</Link></li>
        </ul>
      </section>
    </div>
  )
}

// setIn says where the settings come from, in the words of any
// deployment: Hearth's environment, and a file for the password.
function setIn(passwordFile: boolean): string {
  const env = 'Environment variables (for example a .env file), read when Hearth starts'
  return passwordFile ? `${env}; the password from a secret file` : env
}

// Setting is one part of the settings with the variable that sets it.
function Setting({ label, value, name }: { label: string; value: string; name?: string }) {
  return (
    <div className="sys-row">
      <span className="sys-label">{label}</span>
      <span className="sys-value">
        {value}
        {name && <code className="mail-var">{name}</code>}
      </span>
    </div>
  )
}

function TestMail({ to: first }: { to: string }) {
  const [to, setTo] = useState(first)
  const [answer, setAnswer] = useState<Answer | null>(null)
  useEffect(() => setTo(first), [first])
  const send = useAction(async (e: FormEvent) => {
    e.preventDefault()
    setAnswer(null)
    setAnswer(await api<Answer>('POST', '/admin/mail-server/test', { to: to.trim() }))
  })
  return (
    <form className="card sys-card stack" aria-label="Test mail" onSubmit={(e) => void send.run(e)}>
      <Field label="Send test mail to" type="email" inputMode="email" autoCapitalize="none" spellCheck={false} required maxLength={254}
        value={to} onChange={(e) => setTo(e.target.value)} />
      <div className="actions"><Button kind="primary" type="submit" busy={send.busy}>Send test mail</Button></div>
      <ErrorText error={send.error} />
      {answer && (
        <div className="mail-answer" role="status">
          <Badge tone={answer.sent ? 'ok' : 'warn'}>{answer.sent ? 'Sent' : 'Refused'}</Badge>
          <code className="mail-reply">{answer.sent ? answer.reply : answer.error}</code>
          <span className="muted small">{`${answer.millis} ms`}</span>
        </div>
      )}
    </form>
  )
}
