import { describe, expect, it } from 'vitest'
import { buildScript, emptyFilters, quote, readScript, type Filters } from './sieve'

const junk = { id: 'j1', name: 'Junk' }

describe('Sieve filters', () => {
  it('round-trips the filters through the script', () => {
    const f: Filters = {
      rules: [{ field: 'list', value: 'news.example.org', folderId: 'f1', folderName: 'News', markRead: true }],
      blocked: ['spam@x.example'], vacation: true, include: 'roundcube',
    }
    const script = buildScript(f, junk)
    expect(readScript(script)).toEqual(f)
  })
  it('blocked senders first, then out-of-office, rules, and the user\'s own script last', () => {
    const script = buildScript({
      rules: [{ field: 'from', value: 'boss@work.example', folderId: 'w', folderName: 'Work', markRead: false }],
      blocked: ['a@x.example', 'b@x.example'], vacation: true, include: 'mine',
    }, junk)
    const body = script.split('\r\n').filter((l) => !l.startsWith('#'))
    expect(body).toEqual([
      'require ["fileinto", "mailbox", "mailboxid", "imap4flags", "include"];',
      '',
      'if address :is "from" ["a@x.example", "b@x.example"] {', '\tfileinto :mailboxid "j1" "Junk";', '\tstop;', '}',
      'include :personal "vacation";',
      'if address :contains "from" "boss@work.example" {', '\tfileinto :mailboxid "w" "Work";', '\tstop;', '}',
      'include :personal "mine";',
      '',
    ])
  })
  it('marks read before filing', () => {
    const script = buildScript({ ...emptyFilters(), rules: [{ field: 'subject', value: 'Receipt', folderId: 'r', folderName: 'Receipts', markRead: true }] }, junk)
    expect(script).toContain('if header :contains "subject" "Receipt" {\r\n\taddflag "\\\\Seen";\r\n\tfileinto :mailboxid "r" "Receipts";')
  })
  it('quotes what users type', () => {
    expect(quote('say "hi" \\ bye\nnow')).toBe('"say \\"hi\\" \\\\ bye now"')
  })
  it('ignores scripts that are not ours', () => {
    expect(readScript('require ["fileinto"];\r\nif true { keep; }')).toBeNull()
  })
})
