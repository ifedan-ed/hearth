// @vitest-environment node
import { afterEach, expect, it, vi } from 'vitest'
import { drop, make, watch } from './making'
import { pictureJob } from './pictureJobs'

const api = vi.hoisted(() => vi.fn())
vi.mock('../../api/client', () => ({ api }))
const sample = { data: 'YWJj', mime: 'image/png', width: 1, height: 1 }

afterEach(() => {
  drop(1)
  api.mockReset()
  vi.restoreAllMocks()
})

it('recovers from a malformed picture and releases the preview after a retry', async () => {
  const ready = vi.fn()
  api.mockResolvedValueOnce({ ...sample, data: '%%' }).mockResolvedValueOnce(sample)
  make(1, 0, 'old', ready)
  await vi.waitFor(() => expect(pictureJob(1)?.state).toBe('failed'))
  expect(ready).not.toHaveBeenCalled()
  make(1, 0, 'new', ready)
  await vi.waitFor(() => expect(ready).toHaveBeenCalledOnce())
  const url = pictureJob(1)?.made?.url
  expect(url).toBeTruthy()
  const revoke = vi.spyOn(URL, 'revokeObjectURL')
  drop(1)
  expect(revoke).toHaveBeenCalledWith(url)
  expect(pictureJob(1)).toBeUndefined()
})

it('ignores a late result for a replaced request and notifies only when minimised', async () => {
  const ready = vi.fn()
  let answer!: (result: typeof sample) => void
  api.mockReturnValueOnce(new Promise((resolve) => { answer = resolve })).mockResolvedValue(sample)
  const close = watch(1)
  try {
    make(1, 1, 'first', ready)
    const previous = pictureJob(1)!
    make(1, 2, 'second', ready)
    expect(previous.ctl.signal.aborted).toBe(true)
    answer(sample)
    await vi.waitFor(() => expect(pictureJob(1)?.state).toBe('made'))
    expect(pictureJob(1)?.thread).toBe(2)
    expect(ready).not.toHaveBeenCalled()
  } finally {
    close()
  }
  make(1, 3, 'third', ready)
  await vi.waitFor(() => expect(ready).toHaveBeenCalledOnce())
})
