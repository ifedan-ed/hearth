// The public links of a space: an end the server takes, and links that
// could not be read, which are not "none".
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import { api, ApiError } from '../../api/client'

;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

let down = true
vi.mock('../../api/client', async (real) => ({
  ...(await real<object>()),
  api: vi.fn(async () => {
    if (down) throw new ApiError(503, 'error', '')
    return { links: [{ id: 1, kind: 'page', targetId: 7, title: 'Plan', token: 't', createdBy: 'Olga', hasPassword: false }] }
  }),
}))

const { lastMoment, LinkRow, PublishDialog } = await import('./publish')

it('ends a link at the end of the day, never past the limit of days', () => {
  const now = new Date('2027-01-02T10:00:00').getTime()
  expect(lastMoment('2027-01-05', undefined, now)).toBe(new Date('2027-01-05T23:59:59').toISOString())
  expect(lastMoment('2027-01-03', 7, now)).toBe(new Date('2027-01-03T23:59:59').toISOString())
  // The last day offered, with a limit of one day.
  const end = new Date(lastMoment('2027-01-03', 1, now)).getTime()
  expect(end).toBeLessThanOrEqual(now + 864e5)
  expect(end).toBeGreaterThan(now)
})

it('says that the links could not be read, and reads them again', async () => {
  HTMLDialogElement.prototype.showModal = function () { this.open = true }
  HTMLDialogElement.prototype.close = function () { this.open = false }
  const host = document.body.appendChild(document.createElement('div'))
  const root = createRoot(host)
  await act(async () => root.render(<PublishDialog space={{ id: 1, title: 'Crew' } as never} kind="page" pageId={7} title="Plan" open onClose={() => {}} />))
  const again = [...document.querySelectorAll('button')].find((b) => b.textContent === 'Try again')
  expect(again).toBeTruthy()
  down = false
  await act(async () => again!.click())
  expect(document.querySelectorAll('.pub-link')).toHaveLength(1)
  expect(document.body.textContent).not.toContain('Try again')
  await act(async () => root.unmount())
})

it("shows a page's own links only, however late another page's come", async () => {
  const host = document.body.appendChild(document.createElement('div'))
  const root = createRoot(host)
  const draw = (pageId: number, open: boolean) => act(async () => root.render(<PublishDialog space={{ id: 1, title: 'Crew' } as never} kind="page" pageId={pageId} title="Plan" open={open} onClose={() => {}} />))
  await draw(7, true)
  expect(document.querySelectorAll('.pub-link')).toHaveLength(1)
  await draw(7, false)
  // The next page's answer does not come yet.
  let late: (r: unknown) => void = () => {}
  const waits = () => new Promise((done) => { late = done })
  vi.mocked(api).mockImplementationOnce(waits as never)
  await draw(8, true)
  expect(document.querySelectorAll('.pub-link')).toHaveLength(0)
  const ofEight = late
  await draw(8, false)
  await draw(7, true)
  await act(async () => ofEight({ links: [] }))
  expect(document.querySelectorAll('.pub-link')).toHaveLength(1)
  await act(async () => root.unmount())
  host.remove()
})

it('changes what a link includes after one of its tables left the home', async () => {
  const sent: unknown[] = []
  vi.mocked(api).mockImplementation((async (method: string, _path: string, body: { include: object }) => {
    if (method === 'GET') return { libraries: [], lists: [{ id: 2, title: 'Events' }] }
    sent.push(body)
    return { include: body.include }
  }) as never)
  const host = document.body.appendChild(document.createElement('div'))
  const root = createRoot(host)
  const link = { id: 1, kind: 'space', targetId: 1, path: '/p/s/t', include: { news: false, lists: [1, 2], files: { libraryId: 5, path: '/' } } }
  await act(async () => root.render(<LinkRow space={1} link={link as never} onGone={() => {}} />))
  const news = [...host.querySelectorAll<HTMLElement>('.pub-include-row')].find((r) => r.textContent?.includes('News'))!
  await act(async () => news.querySelector<HTMLElement>('input, button')!.click())
  expect(sent).toEqual([{ include: { news: true, lists: [2], files: undefined } }])
  await act(async () => root.unmount())
  host.remove()
})
