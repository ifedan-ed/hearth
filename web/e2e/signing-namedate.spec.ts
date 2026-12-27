// "Show name and date on the signature" when signing a PDF oneself with a
// certificate (Maintainer, 2026-12-10: a Lancet authors' form showed
// "Digitally signed by … Date: …" beside his drawn signature). On by
// default: the box shows the picture with the name and date beside it.
// Off: the picture alone; the signature is still valid, the certificate
// and time inside it. The choice is remembered for the next signing.
// Pictures of each signed page go to screenshots/signing-namedate (the
// before and after). Needs the PDF engine.
import { expect, test, type Page, type TestInfo } from '@playwright/test'
import { watchPolicy } from './helpers'
import { open, person } from './pdfpage'
import { intoFile, verifySigned } from './signing-helpers'

test.setTimeout(180_000)

let bad: string[] = []
test.beforeEach(({ page }) => { bad = watchPolicy(page) })
test.afterEach(() => expect(bad, 'no policy violations').toEqual([]))

const shots = 'screenshots/signing-namedate'

// signaturePNG draws a signature (a few strokes) and returns it as base64.
async function signaturePNG(page: Page): Promise<string> {
  return page.evaluate(() => {
    const c = document.createElement('canvas')
    c.width = 300; c.height = 90
    const x = c.getContext('2d')!
    x.strokeStyle = '#1e2a5a'; x.lineWidth = 4
    x.beginPath(); x.moveTo(10, 60)
    for (let i = 1; i < 12; i++) x.lineTo(10 + i * 24, i % 2 ? 25 : 65)
    x.stroke()
    return c.toDataURL('image/png').split(',')[1]
  })
}

// signOnce opens Sign a PDF for id, places the signature, sets the switch
// (checking what it showed first) and signs; answers once verified valid.
async function signOnce(page: Page, info: TestInfo, id: number, expectOn: boolean, setOn: boolean, name: string) {
  const phone = page.viewportSize()!.width < 1024
  await page.goto(`/pdf/signing/sign?file=${id}`)
  const layer = page.getByTestId('page-1')
  await expect(layer).toBeVisible({ timeout: 30_000 })
  const l = (await layer.boundingBox())!
  const at = { x: l.width * 0.55, y: l.height * 0.3 }
  if (phone) await layer.tap({ position: at })
  else await layer.click({ position: at })
  const steps = page.getByRole('complementary', { name: 'Signing' })
  if (phone) await page.locator('.sign-self-bar').getByRole('button', { expanded: false }).tap()
  const sw = steps.getByRole('checkbox', { name: 'Show name and date on the signature' })
  await expect(sw).toBeVisible()
  if (expectOn) await expect(sw).toBeChecked()
  else await expect(sw).not.toBeChecked()
  // Only for a certificate signature: a picture alone draws no words.
  await steps.getByRole('radio', { name: 'None: the picture only' }).check()
  await expect(sw).toBeHidden()
  await steps.getByRole('radio', { name: 'My certificate from Hearth' }).check()
  await sw.setChecked(setOn)
  await intoFile(page)
  await page.screenshot({ path: `${shots}/${info.project.name}-${name}-1-choice.png` })
  if (phone) {
    await steps.getByRole('button', { name: 'Close' }).tap()
    await page.locator('.sign-self-bar').getByRole('button', { name: 'Sign', exact: true }).tap()
  } else {
    await steps.getByRole('button', { name: 'Sign', exact: true }).click()
  }
  await verifySigned(page, id)
  await expect(page.getByRole('heading', { name: /^Signatures in / })).toBeVisible({ timeout: 60_000 })
  await expect(page.getByText('Valid', { exact: true })).toBeVisible()
}

test('name and date on the signature: on by default, off shows the picture alone, remembered', async ({ page, baseURL }, info) => {
  const s = await person(page, info, baseURL!, 'snamedate')
  await s.json('POST', '/signing/marks', { role: 'signature', source: 'drawn', png: await signaturePNG(page) })
  await s.json('POST', '/signing/certificates/hearth')
  await s.json('POST', '/files/folder', { path: '/Forms' })
  const made = async (name: string) => {
    const d = await s.json('POST', '/pdf/new', { folder: '/Forms', name, from: 'text', text: "Authors' statement\n\nSignature" })
    return d.id as number
  }

  // Before: the default, name and date shown.
  const on = await made('Statement on')
  await signOnce(page, info, on, true, true, 'on')
  await open(page, on)
  await page.waitForTimeout(1500)
  await page.screenshot({ path: `${shots}/${info.project.name}-on-2-signed.png` })

  // After: turned off; the signature is valid all the same.
  const off = await made('Statement off')
  await signOnce(page, info, off, true, false, 'off')
  const v = await s.json('GET', `/signing/verify?file=${off}`)
  expect(v.signatures.map((x: { status: string }) => x.status)).toEqual(['valid'])
  await open(page, off)
  await page.waitForTimeout(1500)
  await page.screenshot({ path: `${shots}/${info.project.name}-off-2-signed.png` })

  // The next signing starts with the last choice: off.
  const again = await made('Statement again')
  await signOnce(page, info, again, false, true, 'again')
})
