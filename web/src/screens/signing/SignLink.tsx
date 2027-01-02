// The page a signer's link opens (/sign/<token>), signed in or not, one
// step at a time as the server says (SignerView.step): confirm who they
// are (a mailed code, or signing in to Hearth), agree to sign
// electronically (or decline, or ask for paper), then the document with
// their fields, a signature drawn, typed or uploaded and shown in place,
// and Sign. Once everyone has signed, the same link downloads the signed
// document and its signing certificate.
//
// Phones first: one column; while signing, the Sign button sits in a bar
// at the bottom of the screen, so it is at hand under the document whose
// fields show the adopted signature.
import { useCallback, useEffect, useState, type ReactNode } from 'react'
import { api, ApiError } from '../../api/client'
import { Badge, Button, Dialog, ErrorText, Field, Loading, useAction } from '../../ui/ui'
import { NotNow } from '../../ui/waiting'
import { Maker, type Made } from './Maker'
import { NameDateSwitch, useNameDate } from './NameDate'
import { PdfPages } from './PdfPages'
import { base64Of, fieldWords, linkDocURL, linkRecordURL, sapi, statusWords, type FieldKind, type SignerView } from './sapi'
import { check } from '../pdf/rules'
import './signing.css'
import '../../ui/sheet.css'

// Draft is what the signer has entered while signing.
type Draft = { mark: Made | null; values: Record<string, string>; initials: string }

export default function SignLink({ token }: { token: string }) {
  const [view, setView] = useState<SignerView | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [draft, setDraft] = useState<Draft>({ mark: null, values: {}, initials: '' })
  // A new version of the document after signing: the viewer reloads it.
  const [version, setVersion] = useState(0)
  // Name and date on the signature's box (NameDate.tsx).
  const [nameDate, setNameDate] = useNameDate()

  const load = useCallback(() => sapi.view(token).then((v) => { setView(v); setError(null) }, setError), [token])
  useEffect(() => {
    document.title = 'Sign - Hearth Suite'
    void load()
  }, [load])

  const sign = useAction(async () => {
    const v = await sapi.signAs(token, { signature: base64Of(draft.mark!.png), source: draft.mark!.source, initials: draft.initials || undefined, values: draft.values, hideDetails: nameDate ? undefined : true, today: new Date().toLocaleDateString('sv') })
      // It may be signed all the same, the answer lost on the way.
      .catch((e) => sapi.view(token).then((v) => { if (v.step === 'sign') throw e; return v }, () => { throw e }))
    setView(v)
    setVersion((n) => n + 1)
  })

  if (error) {
    const gone = error instanceof ApiError && error.status === 404
    return <Shell>{gone ? <p className="error-text">This signing link is not valid. Ask the sender for a new one.</p> : <NotNow error={error} retry={load} />}</Shell>
  }
  if (!view) return <Shell><Loading /></Shell>
  const showDoc = ['consent', 'sign', 'waiting', 'signed', 'done'].includes(view.step)
  const signing = view.step === 'sign'
  const texts = view.fields.filter((f) => f.kind === 'text')
  // Every text answered, and as its rules ask (the PDF's own script and
  // the server would refuse it otherwise).
  const ready = !!draft.mark && texts.every((f) => { const v = (draft.values[String(f.id)] ?? '').trim(); return v && !check(f.rules, v) })
  const signButton = (cls: string) => (
    <Button kind="primary" className={cls} busy={sign.busy} disabled={!ready} onClick={() => void sign.run()}>Sign</Button>
  )

  return (
    <Shell bar={signing}>
      <div className="sign-link-head">
        <h1>{view.request}</h1>
        <p className="muted">From {view.from}{view.expiresAt && view.status === 'active' ? ` · open until ${new Date(view.expiresAt).toLocaleDateString([], { dateStyle: 'medium' })}` : ''}</p>
        <div className="row wrap">
          <Badge tone={view.status === 'completed' ? 'ok' : view.status === 'active' ? 'accent' : 'warn'}>{statusWords[view.status]}</Badge>
        </div>
        {view.message && <p className="sign-message">{view.message}</p>}
      </div>
      <div className={'sign-work' + (showDoc ? '' : ' sign-work-single')}>
        <aside className="sign-panel stack" aria-label="Signing">
          {view.step === 'verify' && <VerifyStep token={token} view={view} onDone={setView} />}
          {view.step === 'consent' && <ConsentStep token={token} view={view} onDone={setView} />}
          {signing && (
            <SignStep view={view} draft={draft} setDraft={setDraft}>
              {view.fields.some((f) => f.kind === 'signature') && <NameDateSwitch on={nameDate} onChange={setNameDate} />}
              <ErrorText error={sign.error} />
              {signButton('sign-act-wide')}
              <Others token={token} view={view} onDone={setView} />
            </SignStep>
          )}
          {view.step === 'waiting' && <p>Others sign before you. You will get the link again when it is your turn.</p>}
          {view.step === 'signed' && <p>You have signed. You will get the signed document when everyone has.</p>}
          {view.step === 'done' && (
            <div className="stack">
              <p>Everyone has signed.</p>
              <a className="btn btn-primary" href={linkDocURL(token)} download>Signed document</a>
              {view.record && <a className="btn btn-secondary" href={linkRecordURL(token)} download>Signing certificate</a>}
            </div>
          )}
          {view.step === 'closed' && <p>This request is closed: {statusWords[view.status].toLowerCase()}.</p>}
          {view.paperRequested && view.step !== 'closed' && view.step !== 'done' && <p className="muted small">You asked to sign on paper. The sender has been told.</p>}
          {view.others.length > 0 && (
            <div className="stack">
              <h2>Other signers</h2>
              <ul className="sign-others">
                {view.others.map((o) => <li key={o.id}>{o.name} <span className="muted">· {statusWords[o.status]}</span></li>)}
              </ul>
            </div>
          )}
        </aside>
        {showDoc && (
          <PdfPages url={linkDocURL(token) + (version ? `?v=${version}` : '')}
            placed={signing ? view.fields.map((f) => ({
              key: String(f.id), box: f.box, className: 'mine',
              children: f.kind === 'signature' && draft.mark ? <img src={draft.mark.png} alt="Your signature here" /> : <span>{fieldWords[f.kind as FieldKind]}{f.label ? `: ${f.label}` : ''}</span>,
            })) : []} />
        )}
      </div>
      {signing && (
        <div className="sign-act-bar">
          <span className="muted small">{ready ? 'Ready to sign' : draft.mark ? 'Fill in your fields' : 'Add your signature above'}</span>
          {signButton('')}
        </div>
      )}
    </Shell>
  )
}

// VerifyStep: the identity check the sender chose. A mailed code is asked
// for, then typed; a Hearth sign-in sends the person to sign in and back.
function VerifyStep({ token, view, onDone }: { token: string; view: SignerView; onDone: (v: SignerView) => void }) {
  const [sent, setSent] = useState(false)
  const [code, setCode] = useState('')
  const send = useAction(async () => {
    await sapi.sendCode(token)
    setSent(true)
  })
  const check = useAction(async () => onDone(await sapi.checkCode(token, code)))
  const back = `/?then=${encodeURIComponent(`/sign/${token}`)}`
  const switchAccount = useAction(async () => {
    await api('POST', '/auth/signout')
    location.assign(back)
  })
  if (view.verify.method === 'account') {
    return (
      <div className="stack">
        <h2>Sign in</h2>
        <p>Sign in to Hearth as {view.verify.account} to open this document.</p>
        {view.verify.signedInAs
          ? <>
            <p className="muted">You are signed in as {view.verify.signedInAs}.</p>
            <ErrorText error={switchAccount.error} />
            <Button kind="primary" busy={switchAccount.busy} onClick={() => void switchAccount.run()}>Sign in as {view.verify.account}</Button>
          </>
          : <a className="btn btn-primary" href={back}>Sign in</a>}
      </div>
    )
  }
  return (
    <form className="stack" onSubmit={(e) => { e.preventDefault(); if (sent && code.trim()) void check.run() }}>
      <h2>Confirm it is you</h2>
      <p>{sent ? `Enter the code sent to ${view.verify.destination}.` : `We send a code to ${view.verify.destination}.`}</p>
      {sent && (
        <Field label="Code" value={code} inputMode="numeric" autoComplete="one-time-code" maxLength={8} autoFocus
          onChange={(e) => setCode(e.target.value)} />
      )}
      <ErrorText error={send.error || check.error} />
      {sent
        ? <>
          <Button kind="primary" type="submit" busy={check.busy} disabled={!code.trim()}>Confirm</Button>
          <Button type="button" busy={send.busy} onClick={() => void send.run()}>Send a new code</Button>
        </>
        : <Button kind="primary" type="button" busy={send.busy} onClick={() => void send.run()}>Send the code</Button>}
    </form>
  )
}

// ConsentStep: the instance's disclosure, then Agree, Decline or paper.
function ConsentStep({ token, view, onDone }: { token: string; view: SignerView; onDone: (v: SignerView) => void }) {
  const agree = useAction(async () => onDone(await sapi.consent(token)))
  return (
    <div className="stack">
      <h2>Agree to sign electronically</h2>
      <div className="sign-disclosure" tabIndex={0} aria-label="Disclosure">{view.disclosure}</div>
      <ErrorText error={agree.error} />
      <Button kind="primary" busy={agree.busy} onClick={() => void agree.run()}>Agree</Button>
      <Others token={token} view={view} onDone={onDone} declineReason="Did not agree to sign electronically" />
    </div>
  )
}

// Others: decline (with a reason) and asking to sign on paper instead.
function Others({ token, view, onDone, declineReason }: { token: string; view: SignerView; onDone: (v: SignerView) => void; declineReason?: string }) {
  const [open, setOpen] = useState<'decline' | 'paper' | null>(null)
  const [text, setText] = useState('')
  const act = useAction(async () => {
    onDone(open === 'decline' ? await sapi.decline(token, text.trim() || declineReason || '') : await sapi.paper(token, text.trim()))
    setOpen(null)
  })
  const start = (w: 'decline' | 'paper') => {
    setText('')
    setOpen(w)
  }
  return (
    <>
      <div className="row wrap">
        <Button onClick={() => start('decline')}>Decline</Button>
        {!view.paperRequested && <Button onClick={() => start('paper')}>Ask for paper instead</Button>}
      </div>
      <Dialog open={open !== null} title={open === 'decline' ? 'Decline to sign' : 'Ask for paper'} onClose={() => setOpen(null)}>
        <div className="stack">
          {open === 'decline' && <p>The request closes for everyone. The sender sees your reason.</p>}
          <label className="field"><span>{open === 'decline' ? 'Reason' : 'Note to the sender'}</span>
            <textarea rows={3} maxLength={1000} value={text} placeholder={open === 'decline' ? declineReason : ''} onChange={(e) => setText(e.target.value)} />
          </label>
          <ErrorText error={act.error} />
          <div className="row"><Button kind="primary" busy={act.busy} onClick={() => void act.run()}>{open === 'decline' ? 'Decline' : 'Send'}</Button></div>
        </div>
      </Dialog>
    </>
  )
}

// SignStep: the signer's signature (made here), their initials and text
// fields, and where the signature goes; children are the actions.
function SignStep({ view, draft, setDraft, children }: { view: SignerView; draft: Draft; setDraft: (d: Draft) => void; children: ReactNode }) {
  const texts = view.fields.filter((f) => f.kind === 'text')
  const needsInitials = view.fields.some((f) => f.kind === 'initials')
  const pages = [...new Set(view.fields.filter((f) => f.kind === 'signature').map((f) => f.box.page))]
  return (
    <div className="stack">
      <h2>Your signature</h2>
      {draft.mark ? (
        <div className="stack">
          <img className="sign-preview" src={draft.mark.png} alt="Your signature" />
          <Button onClick={() => setDraft({ ...draft, mark: null })}>Change</Button>
        </div>
      ) : <Maker onMade={(m) => setDraft({ ...draft, mark: m })} />}
      {needsInitials && <Field label="Your initials" value={draft.initials} maxLength={10} placeholder="From your name if left empty" onChange={(e) => setDraft({ ...draft, initials: e.target.value })} />}
      {texts.map((f) => {
        const v = draft.values[String(f.id)] ?? ''
        // The field's rule says what is wrong as soon as there is a value.
        const wrong = v.trim() ? check(f.rules, v) : ''
        return (
          <Field key={f.id} label={f.label || 'Text'} value={v} maxLength={f.rules?.maxChars || 500} error={wrong || undefined}
            inputMode={f.rules?.kind === 'number' ? 'decimal' : f.rules?.kind === 'email' ? 'email' : undefined}
            onChange={(e) => setDraft({ ...draft, values: { ...draft.values, [String(f.id)]: e.target.value } })} />
        )
      })}
      {pages.length > 0 && <p className="muted small">{pages.length === 1 ? 'Signature on page ' : 'Signature on pages '}{pages.join(', ')}</p>}
      {children}
    </div>
  )
}

// The page's frame: Hearth's name and the content, no app around it; bar
// leaves room at the bottom for the signing bar on phones.
function Shell({ children, bar }: { children: ReactNode; bar?: boolean }) {
  return (
    <div className={'sign-link' + (bar ? ' with-bar' : '')}>
      <header className="sign-link-bar"><span className="sign-link-brand">Hearth</span><span className="muted">Document signing</span></header>
      <main className="sign-link-main">{children}</main>
    </div>
  )
}
