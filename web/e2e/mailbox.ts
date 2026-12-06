// Reading the mail Hearth itself sends in a test run (sign-in codes,
// reset links, invitations) back from the throwaway mail server
// (MAIL_TEST_DOVECOT=1; playwright.config.ts points Hearth's own mailer
// at it). Any address at hearth.test signs in there with "pass".
import { execFileSync } from 'node:child_process'

const imap = process.env.MAIL_TEST_DOVECOT_IMAP ?? ''

// mailOn: the run has the mail server, so Hearth mails and the mail can
// be read. Specs that need mail skip without it.
export const mailOn = !!process.env.E2E_SMTP && !!imap

// newest is the newest mail in a test mailbox whose subject matches, as
// its raw text, or "".
export function newest(addr: string, subject: RegExp): string {
  const list = execFileSync('curl', ['-s', `imap://${imap}/INBOX`, '-u', `${addr}:pass`, '-X', 'SEARCH ALL'], { encoding: 'utf8' })
  for (const id of (list.match(/\d+/g) ?? []).reverse()) {
    const msg = execFileSync('curl', ['-s', `imap://${imap}/INBOX;MAILINDEX=${id}`, '-u', `${addr}:pass`], { encoding: 'utf8' })
    const subj = msg.match(/^Subject: (.*)$/m)?.[1] ?? ''
    if (subject.test(subj)) return msg
  }
  return ''
}

// linkIn is the first link to path in a mail's text, as the path, query
// and fragment to open (quoted-printable soft breaks and "=3D" undone).
export function linkIn(msg: string, path: string): string {
  const text = msg.replace(/=\r?\n/g, '').replace(/=3D/g, '=')
  const at = text.indexOf(path + '#')
  if (at < 0) return ''
  return text.slice(at).match(/^\S+/)![0]
}
