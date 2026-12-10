// Pasting into a page (docs/notes-syntax/README.md, "Pasting"), at
// desktop, phone and iPhone (WebKit) width. One table, seven columns by
// eight rows with line breaks and bold in its cells, pasted in every
// shape a clipboard gives it (internal/notes/paste/testdata, the same
// files the server's tests read):
//   - HTML as chat answers are copied, and as WebKit makes it from a
//     native app's styled text (no heading cells, a paragraph a line);
//   - plain text with tabs between the cells, a cell's lines on lines of
//     their own;
//   - a Markdown pipe table;
//   - each with a heading before and a nested list after.
// Every one becomes a table in the page, is saved (the save that was
// refused on 2026-12-08: "This change could not be saved exactly"),
// reads the same after a reload and from the file, and scrolls sideways
// in its own box on a phone. Then Markdown, construct by construct, and
// what must stay as typed: prose, Paste as plain text.
// Screenshots np-*.
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { api, isPhone, makeUser, password, shot, signIn, signedIn, unique } from './helpers'

const fixture = (name: string) => readFileSync(fileURLToPath(new URL(`../../internal/notes/paste/testdata/${name}`, import.meta.url)), 'utf8')
const editor = (page: Page) => page.getByRole('textbox', { name: 'Page text' })

async function saved(page: Page) {
  await expect(page.locator('.note-status')).toHaveAttribute('data-status', 'saved', { timeout: 15_000 })
}

// paste hands the editor a clipboard: its HTML and its plain text. The
// event carries a stand-in for the clipboard (the browsers do not let a
// script fill a real one), read by the editor exactly as a real one is.
async function paste(page: Page, data: { html?: string; text?: string }) {
  await editor(page).evaluate((el, d) => {
    const held: Record<string, string> = {}
    if (d.html) held['text/html'] = d.html
    if (d.text) held['text/plain'] = d.text
    const ev = new Event('paste', { bubbles: true, cancelable: true })
    Object.defineProperty(ev, 'clipboardData', { value: { getData: (t: string) => held[t] ?? '', files: [], items: [], types: Object.keys(held) } })
    el.dispatchEvent(ev)
  }, data)
}

// outline is the page's text as it is drawn: every block with its tag,
// marks as tags, a line break as "⏎". Two pages with the same outline
// show the same thing.
async function outline(page: Page): Promise<string> {
  return editor(page).evaluate((root) => {
    const marks = ['strong', 'em', 's', 'code', 'a', 'u', 'mark']
    const blocks = ['h1', 'h2', 'h3', 'h4', 'p', 'li', 'td', 'th', 'tr', 'table', 'ul', 'ol', 'blockquote', 'pre', 'hr']
    const ser = (n: Node): string => {
      if (n.nodeType === Node.TEXT_NODE) return n.textContent ?? ''
      if (!(n instanceof Element)) return ''
      const tag = n.tagName.toLowerCase()
      if (tag === 'br') return n.classList.contains('ProseMirror-trailingBreak') ? '' : '⏎'
      if (tag === 'colgroup' || tag === 'label') return ''
      const inner = Array.from(n.childNodes).map(ser).join('')
      if (marks.includes(tag)) return `<${tag}>${inner}</${tag}>`
      if (!blocks.includes(tag)) return inner
      const box = n.getAttribute('data-checked')
      return `[${tag}${box === null ? '' : box === 'true' ? ':x' : ':o'} ${inner}]`
    }
    // The empty paragraphs the editor keeps at the end are not the page's.
    return Array.from(root.childNodes).map(ser).join('\n').replace(/(\n?\[p \])+$/, '')
  })
}

// newPage makes an empty page and opens it with the caret in its text.
async function newPage(page: Page, a: Awaited<ReturnType<typeof api>>, section: number, title: string): Promise<string> {
  const p = await a.call('POST', `/notes/sections/${section}/pages`, { title }) as { id: string }
  await page.goto(`/notes/p/${p.id}`)
  await expect(editor(page)).toBeVisible()
  await editor(page).click()
  return p.id
}

// fileText is a page's Markdown file.
async function fileText(page: Page, path: string) {
  return (await page.request.get('/api/v1/files/content?path=' + encodeURIComponent(path))).text()
}

type Doc = { type: string; text?: string; content?: Doc[] }
const nodes = (d: Doc, type: string): Doc[] => (d.type === type ? [d] : []).concat((d.content ?? []).flatMap((c) => nodes(c, type)))
const words = (d: Doc): string => (d.type === 'hardBreak' ? '\n' : d.text ?? '') + (d.content ?? []).map(words).join('')

async function start(page: Page, baseURL: string, info: TestInfo, base: string) {
  const name = unique(info, base)
  await makeUser(baseURL, name, { displayName: 'Pat Paste' })
  const a = await api(baseURL, name, password)
  const nb = await a.call('POST', '/notes/notebooks', { name: 'Pastes' }) as { sections: { id: number }[] }
  await signIn(page, name, password)
  await signedIn(page)
  return { a, section: nb.sections[0].id }
}

const shapes: { name: string; title: string; data: () => { html?: string; text?: string }; bold: boolean; lines: boolean; mixed: boolean }[] = [
  { name: 'html', title: 'Copied from a chat answer', data: () => ({ html: fixture('table.html'), text: fixture('table.tsv') }), bold: true, lines: true, mixed: false },
  { name: 'html-paragraphs', title: 'Copied from an app', data: () => ({ html: fixture('table-paragraphs.html'), text: fixture('table.tsv') }), bold: true, lines: true, mixed: false },
  { name: 'tsv', title: 'Tab separated', data: () => ({ text: fixture('table.tsv') }), bold: false, lines: true, mixed: false },
  { name: 'markdown', title: 'Markdown table', data: () => ({ text: fixture('pipe-table.md') }), bold: true, lines: false, mixed: false },
  { name: 'mixed-html', title: 'Mixed HTML', data: () => ({ html: fixture('mixed.html'), text: fixture('mixed.txt') }), bold: true, lines: true, mixed: true },
  { name: 'mixed-text', title: 'Mixed text', data: () => ({ text: fixture('mixed.txt') }), bold: false, lines: true, mixed: true },
  { name: 'mixed-markdown', title: 'Mixed Markdown', data: () => ({ text: fixture('mixed.md') }), bold: true, lines: false, mixed: true },
]

test('notes paste: one table in every clipboard shape', async ({ page, baseURL }, info) => {
  test.setTimeout(300_000)
  const { a, section } = await start(page, baseURL!, info, 'npt')
  const refused: string[] = []
  page.on('response', (r) => { if (r.url().includes('/notes/pages/') && r.request().method() === 'PUT' && r.status() >= 400) refused.push(`${r.status()} ${r.url()}`) })

  for (const s of shapes) {
    const id = await newPage(page, a, section, s.title)
    await paste(page, s.data())
    const table = editor(page).locator('table')
    await expect(table, s.name).toHaveCount(1)
    await expect(table.locator('tr'), s.name).toHaveCount(8)
    await expect(table.locator('tr').first().locator('th'), s.name).toHaveCount(7)
    await expect(table.locator('tr').nth(1).locator('td'), s.name).toHaveCount(7)
    await expect(table.locator('td')).toHaveCount(49)
    const first = table.locator('tr').nth(1).locator('td').first()
    await expect(first).toHaveText('Alder Creek / Pine Hollow, North')
    await expect(first.locator('strong'), `${s.name}: bold`).toHaveCount(s.bold ? 1 : 0)
    // A cell of four lines keeps its three line breaks.
    const second = table.locator('tr').nth(1).locator('td').nth(1)
    await expect(second.locator('br:not(.ProseMirror-trailingBreak)'), `${s.name}: line breaks`).toHaveCount(s.lines ? 3 : 0)
    await expect(table.locator('tr').last().locator('td').first()).toHaveText('Hazel Bay, South')
    await expect(table.locator('tr').last().locator('td').last()).toContainText('Night market: daily.')
    if (s.mixed) {
      // The list after the table, three levels deep.
      await expect(editor(page).locator('ul ul ul li')).toHaveText('Paid by the month.')
      await expect(editor(page).locator(':scope > ul > li')).toHaveCount(2)
    }

    // Saved: no refusal, and the file holds the table.
    await saved(page)
    await expect(page.getByText('could not be saved')).toHaveCount(0)
    expect(refused, `${s.name}: a save was refused`).toEqual([])
    const file = await fileText(page, `/Notebooks/Pastes/General/${s.title}.md`)
    expect(file, s.name).toContain('| Town / Region | Size & Nearest City |')
    expect(file.split('\n').filter((l) => l.startsWith('|')).length, `${s.name}: the table's lines in the file`).toBe(9)
    // (The writer escapes a "~" in text: it could start a strikethrough.)
    if (s.lines) expect(file).toContain('\\~23k–33k.<br>Alder Creek:<br>\\~2 hrs to the capital.<br>Pine Hollow: remote, on the old highway.')
    if (s.bold) expect(file).toContain('| **Alder Creek / Pine Hollow, North** |')

    // A wide table scrolls sideways in its own box; the page does not.
    const box = await editor(page).locator('.tableWrapper').evaluate((w) => {
      const doc = document.scrollingElement!
      const cols = Array.from(w.querySelectorAll('tr:first-child th')).map((c) => c.getBoundingClientRect().width)
      w.scrollLeft = w.scrollWidth
      const last = w.querySelector('tr:first-child th:last-child')!.getBoundingClientRect()
      const r = { scrolls: w.scrollWidth > w.clientWidth + 1, moved: w.scrollLeft > 0, narrowest: Math.min(...cols), lastRight: last.right, vw: innerWidth, sideways: doc.scrollWidth > doc.clientWidth + 1 }
      return r
    })
    expect(box.sideways, `${s.name}: the page scrolls sideways`).toBe(false)
    expect(box.narrowest, `${s.name}: a column is squeezed`).toBeGreaterThanOrEqual(139)
    if (isPhone(info)) {
      expect(box.scrolls && box.moved, `${s.name}: the table does not scroll in its box`).toBe(true)
      expect(box.lastRight, `${s.name}: the last column cannot be reached`).toBeLessThanOrEqual(box.vw)
      if (s.name === 'html') await shot(page, info, 'np-table-scrolled')
    }
    await editor(page).locator('.tableWrapper').evaluate((w) => { w.scrollLeft = 0 })
    await shot(page, info, `np-${s.name}`)

    // The same after a reload, and as the file reads.
    const before = await outline(page)
    await page.reload()
    await expect(editor(page).locator('table tr')).toHaveCount(8)
    expect(await outline(page), `${s.name}: the page changed over a reload`).toBe(before)
    const read = (await a.call('GET', `/notes/pages/${id}`) as { doc: Doc }).doc
    const tables = nodes(read, 'table')
    expect(tables.length, s.name).toBe(1)
    expect(nodes(tables[0], 'tableRow').length).toBe(8)
    expect(nodes(tables[0], 'tableHeader').length).toBe(7)
    expect(nodes(tables[0], 'tableCell').length).toBe(49)
    const cell = nodes(tables[0], 'tableCell')[1]
    expect(words(cell), `${s.name}: the cell as the file reads`).toBe(s.lines ? '~23k–33k.\nAlder Creek:\n~2 hrs to the capital.\nPine Hollow: remote, on the old highway.' : '~23k–33k. Alder Creek: ~2 hrs to the capital. Pine Hollow: remote, on the old highway.')
  }
})

test('notes paste: Markdown becomes the page\'s own blocks', async ({ page, baseURL }, info) => {
  test.setTimeout(120_000)
  const { a, section } = await start(page, baseURL!, info, 'npm')
  const id = await newPage(page, a, section, 'Markdown')
  await paste(page, { text: fixture('markdown.md') })
  const ed = editor(page)
  await expect(ed.locator('h1')).toHaveText('Trip notes')
  await expect(ed.locator('h2')).toHaveText('Setext heading')
  const para = ed.locator(':scope > p').first()
  await expect(para.locator('strong')).toHaveText('bold')
  await expect(para.locator('em')).toHaveText('italic')
  await expect(para.locator('s')).toHaveText('struck')
  await expect(para.locator('code')).toHaveText('code')
  await expect(para.locator('a')).toHaveAttribute('href', 'https://example.org/guide')
  // A line's end inside a paragraph stays a line's end.
  await expect(para.locator('br:not(.ProseMirror-trailingBreak)')).toHaveCount(1)
  await expect(ed.locator('blockquote')).toContainText('A quote,')
  await expect(ed.locator(':scope > ul:not([data-type]) > li')).toHaveCount(3)
  await expect(ed.locator('ul ul ol > li')).toHaveText(['Deep one', 'Deep two'])
  await expect(ed.locator(':scope > ol > li')).toHaveText(['One', 'Two'])
  await expect(ed.locator('ul[data-type="taskList"] > li')).toHaveCount(2)
  await expect(ed.locator('ul[data-type="taskList"] > li[data-checked="true"] > div')).toHaveText('Send the form')
  await expect(ed.locator('pre code')).toContainText('return "Hello, " + name  # not a heading')
  await expect(ed.locator('pre code')).toHaveClass(/language-python/)
  const rows = ed.locator('table tr')
  await expect(rows).toHaveCount(3)
  await expect(rows.nth(1).locator('td').first().locator('strong')).toHaveText('Lagos')
  await expect(rows.nth(1).locator('td').nth(1).locator('br:not(.ProseMirror-trailingBreak)')).toHaveCount(1)
  await expect(rows.nth(1).locator('td').nth(2)).toHaveText('a | b')
  await expect(rows.nth(2).locator('td').nth(1).locator('em')).toHaveText('cool')
  await expect(rows.nth(2).locator('td').nth(2).locator('code')).toHaveText('40')
  await expect(ed.locator('hr')).toHaveCount(1)
  await expect(ed.locator(':scope > p').last()).toHaveText('Last line.')
  // Nothing of the Markdown is left as its signs.
  expect(await ed.innerText()).not.toMatch(/^#|\*\*|```|~~/m)

  await saved(page)
  await expect(page.getByText('could not be saved')).toHaveCount(0)
  await shot(page, info, 'np-markdown')
  const before = await outline(page)
  await page.reload()
  await expect(ed.locator('table tr')).toHaveCount(3)
  expect(await outline(page)).toBe(before)
  const file = await fileText(page, '/Notebooks/Pastes/General/Markdown.md')
  for (const line of ['# Trip notes', '- [x] Send the form', '```python', '| **Lagos** | busy<br>warm | a \\| b |', '> A quote,']) expect(file).toContain(line)
  const read = (await a.call('GET', `/notes/pages/${id}`) as { doc: Doc }).doc
  expect(nodes(read, 'heading').length).toBe(2)
  expect(nodes(read, 'taskItem').length).toBe(2)
  expect(nodes(read, 'codeBlock').length).toBe(1)

  // One pasted line with marks goes into the line being written.
  await newPage(page, a, section, 'In a line')
  await page.keyboard.type('Please ')
  await paste(page, { text: 'call **now**' })
  await expect(ed.locator('p').first()).toHaveText('Please call now')
  await expect(ed.locator('p').first().locator('strong')).toHaveText('now')
  await expect(ed.locator(':scope > p')).toHaveCount(1)
  await saved(page)
})

test('notes paste: prose and Paste as plain text stay as typed', async ({ page, baseURL }, info) => {
  const { a, section } = await start(page, baseURL!, info, 'npp')
  const asked: string[] = []
  page.on('request', (r) => { if (r.url().endsWith('/notes/paste')) asked.push(r.postData() ?? '') })
  const ed = editor(page)

  // Plain words: pasted at once, the server not asked.
  await newPage(page, a, section, 'Prose')
  await paste(page, { text: 'Dear Ada,\nSee you at 10.30 - bring my_notes_final.txt and 2 * 3 pens.' })
  await expect(ed.locator(':scope > p')).toHaveText(['Dear Ada,', 'See you at 10.30 - bring my_notes_final.txt and 2 * 3 pens.'])
  expect(asked).toEqual([])

  // Words with a sign of Markdown that is none: asked, and pasted as typed.
  await newPage(page, a, section, 'Signs')
  await paste(page, { text: 'the snake _case_x name' })
  await expect(ed.locator(':scope > p').first()).toHaveText('the snake _case_x name')
  await expect(ed.locator('em')).toHaveCount(0)
  expect(asked.length).toBe(1)
  await saved(page)

  // Paste as plain text (Shift held): Markdown stays as its text.
  await newPage(page, a, section, 'As text')
  await page.keyboard.down('Shift')
  await paste(page, { text: '# Not a heading\n| a | b |' })
  await page.keyboard.up('Shift')
  await expect(ed.locator(':scope > p')).toHaveText(['# Not a heading', '| a | b |'])
  await expect(ed.locator('h1, table')).toHaveCount(0)
  expect(asked.length).toBe(1)
  await saved(page)
  await expect(page.getByText('could not be saved')).toHaveCount(0)

  // The editor's own copy of a table is pasted as cut, not sent away.
  await newPage(page, a, section, 'Own copy')
  await paste(page, { html: '<table data-pm-slice="0 0 []"><tbody><tr><th><p>A</p></th><th><p>B</p></th></tr><tr><td><p>1</p></td><td><p>2</p><p>two</p></td></tr></tbody></table>', text: 'A\tB\n1\t2' })
  await expect(ed.locator('table tr')).toHaveCount(2)
  expect(asked.length).toBe(1)
  // A cell of two paragraphs (Enter in a cell makes one) is saved, as
  // lines of the cell.
  await saved(page)
  await expect(page.getByText('could not be saved')).toHaveCount(0)
  expect(await fileText(page, '/Notebooks/Pastes/General/Own copy.md')).toContain('| 1 | 2<br>two |')
})
