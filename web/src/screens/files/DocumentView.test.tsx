import { act, type ReactNode } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { DocumentView } from './DocumentView'
import { TEXT_MAX } from './paths'

// Keep the real viewer, page lifetime and download logic. Stand in for
// the worker and mark each canvas with the document that drew on it.
const getDocument = vi.hoisted(() => vi.fn())
vi.mock('../../lib/pdfjs', () => ({ pdfjs: { getDocument }, keptWorker: () => ({}), dataOptions: {} }))
// Print has its own tests (e2e/pdf-print.spec.ts).
vi.mock('../pdf/print/Print', () => ({ PrintHere: () => null }))
vi.mock('../../modules/pdf', () => ({ isPDF: vi.fn() }))
vi.mock('../../ui/ui', () => ({
  Dialog: ({ children }: { children: ReactNode }) => <div>{children}</div>,
  Loading: () => <span>Loading</span>,
  IconButton: ({ label }: { label: string }) => <button aria-label={label} />,
}))

let host: HTMLElement
let root: Root
const revoke = vi.fn()

beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true)
  let next = 0
  vi.stubGlobal('URL', class extends URL {
    static createObjectURL() { return `blob:local-${++next}` }
    static revokeObjectURL = revoke
  })
  vi.stubGlobal('IntersectionObserver', class {
    constructor(private callback: (entries: { target: Element; isIntersecting: boolean }[]) => void) {}
    observe(target: Element) { this.callback([{ target, isIntersecting: true }]) }
    disconnect() {}
  })
  host = document.body.appendChild(document.createElement('div'))
  root = createRoot(host)
})
afterEach(() => {
  act(() => root.unmount())
  host.remove()
  vi.unstubAllGlobals()
  getDocument.mockReset()
  revoke.mockClear()
})

function documentOf(id: string) {
  return {
    numPages: 1,
    getPage: async () => ({
      getViewport: () => ({ width: 200, height: 300 }),
      render: ({ canvas }: { canvas: HTMLCanvasElement }) => {
        canvas.dataset.drawn = id
        return { promise: Promise.resolve(), cancel: vi.fn() }
      },
    }),
  }
}

async function show(source: { data: Uint8Array } | { url: string }) {
  await act(async () => root.render(<DocumentView {...source} name="Review.pdf" onClose={() => {}} />))
  await act(async () => { await vi.dynamicImportSettled() })
}

test('changing page zoom repaints without fetching the PDF again', async () => {
  getDocument.mockReturnValueOnce({ promise: Promise.resolve(documentOf('original')), destroy: vi.fn() })
  await show({ url: '/review.pdf' })
  const canvas = host.querySelector('canvas')!
  const zoom = host.querySelector('select')!
  expect(zoom.value).toBe('1')
  delete canvas.dataset.drawn
  await act(async () => {
    zoom.value = '2'
    zoom.dispatchEvent(new Event('change', { bubbles: true }))
  })
  expect(canvas.dataset.drawn).toBe('original')
  expect(canvas.parentElement?.style.getPropertyValue('--page-zoom')).toBe('2')
  expect(getDocument).toHaveBeenCalledOnce()
})

test('switching local PDFs of the same name and length clears the old page and download', async () => {
  const destroy = vi.fn()
  getDocument.mockReturnValueOnce({ promise: Promise.resolve(documentOf('first')), destroy })
  await show({ data: new Uint8Array([1]) })
  const first = host.querySelector('canvas')!
  expect(first.dataset.drawn).toBe('first')
  expect(host.querySelector('a')?.getAttribute('href')).toBe('blob:local-1')

  let finish!: () => void
  const promise = new Promise((resolve) => { finish = () => resolve(documentOf('second')) })
  getDocument.mockReturnValueOnce({ promise, destroy: vi.fn() })
  await show({ data: new Uint8Array([2]) })
  expect(destroy).toHaveBeenCalledOnce()
  expect(host.querySelector('canvas')).toBeNull()
  expect(first.width).toBe(0)
  expect(revoke).toHaveBeenCalledWith('blob:local-1')
  expect(host.querySelector('a')?.getAttribute('href')).toBe('blob:local-2')
  await act(async () => { finish() })
  expect(host.querySelector('canvas')?.dataset.drawn).toBe('second')

  getDocument.mockReturnValueOnce({ promise: Promise.resolve(documentOf('remote')), destroy: vi.fn() })
  await show({ url: '/remote.pdf' })
  expect(revoke).toHaveBeenCalledWith('blob:local-2')
  expect(host.querySelector('a')).toBeNull()
  expect(host.querySelector('canvas')?.dataset.drawn).toBe('remote')
})

test('a failed page is reported, and a late load cannot replace a newer document', async () => {
  const broken = { numPages: 1, getPage: async () => { throw new Error('Bad page') } }
  getDocument.mockReturnValueOnce({ promise: Promise.resolve(broken), destroy: vi.fn() })
  await show({ data: new Uint8Array([1]) })
  expect(host.querySelector('[role=status]')?.textContent).toBe('Cannot show this PDF')

  let finish!: () => void
  const promise = new Promise((resolve) => { finish = () => resolve(documentOf('late')) })
  getDocument.mockReturnValueOnce({ promise, destroy: vi.fn() })
  await show({ data: new Uint8Array([2]) })
  expect(host.querySelector('[role=status]')).toBeNull()
  getDocument.mockReturnValueOnce({ promise: Promise.resolve(documentOf('current')), destroy: vi.fn() })
  await show({ data: new Uint8Array([3]) })
  await act(async () => { finish() })
  expect(host.querySelector('canvas')?.dataset.drawn).toBe('current')
})

test('one page that cannot be drawn leaves the others', async () => {
  const whole = documentOf('fine')
  getDocument.mockReturnValueOnce({ promise: Promise.resolve({ numPages: 2, getPage: async (n: number) => { if (n === 1) throw new Error('Bad page'); return whole.getPage() } }), destroy: vi.fn() })
  await show({ data: new Uint8Array([1]) })
  expect(host.querySelector('[role=status]')).toBeNull()
  expect(host.querySelectorAll('canvas')[1]?.dataset.drawn).toBe('fine')
})

async function showText(url: string, textBytes: number) {
  await act(async () => root.render(<DocumentView url={url} textBytes={textBytes} name="terms.txt"
    download={url + '&download=1'} onClose={() => {}} />))
  await act(async () => { await vi.dynamicImportSettled() })
}

test('text preserves literal UTF-8 across chunks and never opens PDF or a file outside the selected URL', async () => {
  const url = '/content?expectedFileId=9&expectedEtag=current'
  const bytes = new TextEncoder().encode('\uFEFF<em>café</em>\r\nnext')
  const fetchText = vi.fn(async () => new Response(new ReadableStream<Uint8Array>({
    start(c) {
      for (const byte of bytes) c.enqueue(new Uint8Array([byte]))
      c.close()
    },
  })))
  vi.stubGlobal('fetch', fetchText)
  await showText(url, bytes.length)
  expect(fetchText).toHaveBeenCalledExactlyOnceWith(url, expect.objectContaining({ mode: 'same-origin', redirect: 'error' }))
  expect(host.querySelector('pre')?.textContent).toBe('<em>café</em>\nnext')
  expect(host.querySelector('em')).toBeNull()
  expect(host.querySelector('a')?.getAttribute('href')).toBe(url + '&download=1')
  expect(getDocument).not.toHaveBeenCalled()
})

test('oversized text is refused before fetch and a larger stream is cancelled without displaying a prefix', async () => {
  const cancel = vi.fn()
  const fetchText = vi.fn(async () => new Response(new ReadableStream<Uint8Array>({
    start(c) {
      c.enqueue(new TextEncoder().encode('prefix'))
      c.enqueue(new Uint8Array(TEXT_MAX))
    },
    cancel,
  })))
  vi.stubGlobal('fetch', fetchText)
  await showText('/too-large', TEXT_MAX + 1)
  expect(fetchText).not.toHaveBeenCalled()
  expect(host.querySelector('[role=status]')?.textContent).toContain('2 MB')
  await showText('/unknown-length', 10)
  expect(fetchText).toHaveBeenCalledOnce()
  expect(cancel).toHaveBeenCalledOnce()
  expect(host.querySelector('[role=status]')?.textContent).toContain('2 MB')
  expect(host.querySelector('pre')).toBeNull()
  expect(host.querySelector('a')?.download).toBe('terms.txt')
})

test('text rejects binary, malformed UTF-8, unavailable and incomplete responses and handles an empty file', async () => {
  const cases: [Response, number, string][] = [
    [new Response('a\0b'), 3, 'binary'],
    [new Response(new Uint8Array([0xc3])), 1, 'different text encoding'],
    [new Response('error', { status: 404 }), 5, 'unavailable'],
    [new Response('one'), 4, 'changed'],
    [new Response('extra'), 4, 'changed'],
    [new Response(''), 0, 'empty'],
  ]
  for (const [i, [res, size, message]] of cases.entries()) {
    vi.stubGlobal('fetch', vi.fn(async () => res))
    await showText('/content?expectedFileId=' + i, size)
    expect(host.querySelector('[role=status]')?.textContent).toContain(message)
    expect(host.querySelector('pre')).toBeNull()
  }
})

test('replacing a text selection aborts its request and ignores a late completion', async () => {
  let finish!: (response: Response) => void
  const previous = new Promise<Response>((resolve) => { finish = resolve })
  const fetchText = vi.fn<typeof fetch>().mockReturnValueOnce(previous).mockResolvedValueOnce(new Response('new'))
  vi.stubGlobal('fetch', fetchText)
  await showText('/content?expectedEtag=1', 3)
  const first = fetchText.mock.calls[0][1]!.signal!
  expect(first.aborted).toBe(false)
  await showText('/content?expectedEtag=2', 3)
  expect(first.aborted).toBe(true)
  expect(host.querySelector('pre')?.textContent).toBe('new')
  await act(async () => { finish(new Response('old')) })
  expect(host.querySelector('pre')?.textContent).toBe('new')
  const second = fetchText.mock.calls[1][1]!.signal!
  act(() => root.render(null))
  expect(second.aborted).toBe(true)
})
