// Made-up Copilot chats, answered in the page in place of the server's, so
// that their times are the same in every run: for the history's test
// (copilot-side.spec.ts) and the manual's picture (docs-shots.spec.ts).
import type { Page } from '@playwright/test'

/** The moment the chats are seen at: a Thursday afternoon. */
export const now = new Date('2026-10-22T16:30:00Z')

const folders = ['Cardiology', 'Portugal trip', 'House'].map((name, i) => ({ id: i + 1, name, position: i, updatedAt: now.toISOString() }))

type Made = { title: string; ago: [days: number, hour: number, minute: number]; folder?: number; pinned?: boolean; share?: string }
const made: Made[] = [
  { title: 'Revision plan for the winter exams', ago: [2, 9, 12], pinned: true },
  { title: 'Weekly meals and shopping list', ago: [4, 18, 40], pinned: true },
  { title: 'Heart murmurs: timing, site and radiation', ago: [0, 15, 48] },
  { title: 'Questions to ask when viewing a flat', ago: [0, 11, 5] },
  { title: 'Train or bus from Porto to Coimbra', ago: [0, 8, 20] },
  { title: 'Kidney physiology flash cards', ago: [1, 20, 15], share: 'x' },
  { title: 'Repotting a peace lily', ago: [1, 13, 2] },
  { title: 'How to read a chest X-ray step by step', ago: [3, 17, 30] },
  { title: 'Paint colours for a small north-facing room', ago: [4, 10, 0] },
  { title: 'Spaced repetition: how long between reviews', ago: [9, 12, 0] },
  { title: 'Packing list for ten days with hand luggage', ago: [14, 12, 0] },
  { title: 'Acid and base: a worked example', ago: [29, 12, 0] },
  { title: 'Fixing a dripping kitchen tap', ago: [36, 12, 0] },
  { title: 'ECG leads and the areas they show', ago: [1, 9, 0], folder: 1 },
  { title: 'Heart failure drugs compared', ago: [5, 9, 0], folder: 1 },
  { title: 'Lisbon in three days', ago: [6, 9, 0], folder: 2 },
]
const chats = made.map(({ ago: [days, h, m], ...c }, i) => {
  const at = new Date(Date.UTC(2026, 9, 22 - days, h, m)).toISOString()
  return { id: i + 1, archived: false, pinned: false, createdAt: at, updatedAt: at, ...c }
}).sort((a, b) => b.updatedAt.localeCompare(a.updatedAt))

/** The chat the pictures have open. */
export const openChat = chats.find((c) => c.title.startsWith('Heart murmurs'))!.id

const question = 'How do I tell the common heart murmurs apart?'
const answer = 'Work through three things in order:\n\n1. **Timing.** Feel the pulse as you listen: a murmur with the pulse is systolic, one after it is diastolic.\n2. **Site.** Note where it is loudest: the right upper edge for the aortic valve, the apex for the mitral valve.\n3. **Radiation.** Aortic stenosis carries to the neck, mitral regurgitation to the armpit.\n\n| Murmur | Timing | Loudest | Carries to |\n| --- | --- | --- | --- |\n| Aortic stenosis | Systolic | Right upper edge | Neck |\n| Mitral regurgitation | Systolic | Apex | Armpit |\n| Aortic regurgitation | Early diastolic | Left lower edge | None |\n| Mitral stenosis | Mid diastolic | Apex | None |'

/**
 * madeUpChats gives the page these chats, folders and time zone; pages of
 * size chats, as the server sends its fifty.
 */
export async function madeUpChats(page: Page, { size = 50, timeZone = '' } = {}) {
  await page.clock.setFixedTime(now)
  await page.route('**/api/v1/me/timezone', (r) => r.fulfill({ json: { timeZone } }))
  await page.route('**/api/v1/copilot/folders', (r) => r.fulfill({ json: { folders } }))
  await page.route(/\/api\/v1\/copilot\/chats(\?.*)?$/, (r) => {
    const q = new URL(r.request().url()).searchParams
    const folder = q.get('folder'), pinned = q.get('pinned'), from = Number(q.get('before') ?? 0)
    const found = q.get('archived') === 'true' ? [] : chats.filter((c) => (pinned === null || String(c.pinned) === pinned)
      && (folder === null || (folder === 'none' ? !c.folder : String(c.folder) === folder)))
    return r.fulfill({ json: { chats: found.slice(from, from + size), next: found.length > from + size ? String(from + size) : undefined } })
  })
  await page.route(/\/api\/v1\/copilot\/chats\/\d+(\?.*)?$/, (r) => {
    const id = Number(new URL(r.request().url()).pathname.split('/').pop())
    return r.fulfill({ json: { ...chats.find((c) => c.id === id)!, busy: false, more: false, sources: [],
      items: [{ id: '1', kind: 'user', text: question }, { id: '2', kind: 'answer', text: answer, run: 1 }],
      turns: [{ message: 1, run: 1, versions: [1], attachments: [], runs: [{ id: 1, model: 'standin', prompt: 1, state: 'done', steps: 0, tokensIn: 10, tokensOut: 10 }] }] } })
  })
}
