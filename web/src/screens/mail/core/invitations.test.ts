import { describe, expect, it } from 'vitest'
import { calendarPart, describeRule, describeWhen } from './invitations'
import type { Email } from './types'

const fmt = (d: Date) => d.toISOString().slice(0, 10)

describe('invitations', () => {
  it('repeat rules in words', () => {
    expect(describeRule('FREQ=WEEKLY;UNTIL=20270226T090000Z;INTERVAL=1;BYDAY=TU;WKST=MO', fmt)).toBe('Every week on Tuesday, until 2027-02-26')
    expect(describeRule('FREQ=MONTHLY;COUNT=6;BYDAY=1SU', fmt)).toBe('Every month on first Sunday, 6 times')
    expect(describeRule('FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR')).toBe('Every weekday')
    expect(describeRule('FREQ=DAILY;INTERVAL=2')).toBe('Every 2 days')
    expect(describeRule('FREQ=WEEKLY;BYDAY=MO,WE')).toBe('Every week on Monday and Wednesday')
    expect(describeRule('FREQ=SECONDLY')).toBe('Repeats')
  })
  it('a repeat ends on the day its last instant has', () => {
    const at = (d: Date) => d.toISOString()
    expect(describeRule('FREQ=DAILY;UNTIL=20270227T045959Z', at)).toBe('Every day, until 2027-02-27T04:59:59.000Z')
    expect(describeRule('FREQ=DAILY;UNTIL=20270226T235959Z', fmt)).toBe('Every day, until 2027-02-26')
    expect(describeRule('FREQ=DAILY;UNTIL=20270226', fmt)).toBe('Every day, until 2027-02-26')
  })
  it('times in the viewer zone, all-day spans without times', () => {
    expect(describeWhen('2026-12-24', '2026-12-25', true, 'en-GB')).toMatch(/^Thu,? 24 Dec 2026$/)
    expect(describeWhen('2026-12-24', '2026-12-27', true, 'en-GB')).toMatch(/^Thu,? 24 Dec 2026 – Sat,? 26 Dec 2026$/)
    expect(describeWhen('2026-12-03T09:00:00Z', '2026-12-03T10:00:00Z', false, 'en-GB')).toMatch(/^Thu,? 3 Dec 2026, \d\d:00 – \d\d:00$/)
  })
  it('finds the calendar part by type or name', () => {
    const base = { acct: 'a', id: 'e', threadId: 't', mailboxIds: {}, keywords: {}, from: null, to: null, subject: '', receivedAt: '', preview: '', hasAttachment: true, size: 1 } as Email
    const part = (type: string, name: string | null) => ({ partId: '2', blobId: 'b', size: 1, name, type, disposition: 'attachment', cid: null })
    expect(calendarPart({ ...base, attachments: [part('text/calendar', null)] })).not.toBeNull()
    expect(calendarPart({ ...base, attachments: [part('application/octet-stream', 'invite.ics')] })).not.toBeNull()
    expect(calendarPart({ ...base, attachments: [part('application/pdf', 'a.pdf')] })).toBeNull()
  })
})
