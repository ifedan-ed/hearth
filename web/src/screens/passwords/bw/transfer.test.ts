// @vitest-environment node
// Importers and exporters, with made-up files in each documented format.
import { describe, expect, it } from 'vitest'
import { encryptText, newSymKey, type Argon2 } from './crypto'
import { blankItem, HIDDEN, LOGIN, NOTE, TEXT } from './model'
import { bitwardenCsv, csv, exportPlain, exportProtected, NeedPassword, passwordsAppCsv, passwordsAppJson, parseImport } from './transfer'

const noArgon2: Argon2 = async () => {
  throw new Error('not used')
}
const open = { argon2: noArgon2 }

describe('CSV', () => {
  it('reads quotes, doubled quotes, line breaks in fields and a BOM', () => {
    expect(csv('﻿a,"b ""c""","d\ne"\r\n1,2,3\n')).toEqual([['a', 'b "c"', 'd\ne'], ['1', '2', '3']])
    expect(csv('x\n\n\ny\n')).toEqual([['x'], ['y']])
  })
})

describe('Passwords app exports', () => {
  const json = JSON.stringify({
    version: 3, encrypted: false,
    folders: [{ id: 'a', label: 'Fake bank', parent: '00000000-0000-0000-0000-000000000000' }, { id: 'b', label: 'Cards', parent: 'a' }],
    tags: [{ id: 't', label: 'money' }],
    passwords: [{ label: 'Fake bank login', username: 'ada', password: 'p1', url: 'https://bank.example.test', notes: 'n', folder: 'b', favorite: true, tags: ['t'],
      customFields: [{ label: 'Answer', type: 'secret', value: 'x' }, { label: 'Mail', type: 'email', value: 'a@b.test' }] }],
  })
  it('reads the JSON export: folders as paths, tags and custom fields', () => {
    const p = passwordsAppJson(json)
    expect(p.folders).toEqual(['Fake bank/Cards'])
    const it = p.items[0]
    expect(it).toMatchObject({ name: 'Fake bank login', notes: 'n', favorite: true, type: LOGIN })
    expect(it.login).toMatchObject({ username: 'ada', password: 'p1', uris: [{ uri: 'https://bank.example.test', match: null }] })
    expect(it.fields).toEqual([
      { name: 'Answer', value: 'x', type: HIDDEN, linkedId: null },
      { name: 'Mail', value: 'a@b.test', type: TEXT, linkedId: null },
      { name: 'Tags', value: 'money', type: TEXT, linkedId: null },
    ])
  })
  it('refuses an encrypted export, saying what to do', () => {
    expect(() => passwordsAppJson('{"version":3,"encrypted":true,"passwords":"x"}')).toThrow(/without a password/)
  })
  it('reads the predefined CSV', () => {
    const text = '"Label","Username","Password","Notes","Url","Custom Fields","Folder Label","Tag Labels","Favorite","Edited","Id","Revision","Folder Id"\n' +
      '"Fake forum","ada","p2","line 1\nline 2","https://forum.example.test","PIN, secret: 9999\nColour, text: blue","Fake bank","a, b","true","x","y","z","w"\n'
    const p = passwordsAppCsv(text)
    expect(p.folders).toEqual(['Fake bank'])
    expect(p.items[0]).toMatchObject({ name: 'Fake forum', notes: 'line 1\nline 2', favorite: true })
    expect(p.items[0].fields).toEqual([
      { name: 'PIN', value: '9999', type: HIDDEN, linkedId: null },
      { name: 'Colour', value: 'blue', type: TEXT, linkedId: null },
      { name: 'Tags', value: 'a, b', type: TEXT, linkedId: null },
    ])
  })
})

describe('Bitwarden', () => {
  it('reads its CSV', () => {
    const p = bitwardenCsv('folder,favorite,type,name,notes,fields,reprompt,login_uri,login_username,login_password,login_totp\n' +
      'Work,1,login,Fake shop,,"Size: M\nColour: red",0,"https://a.test,https://b.test",ada,p3,JBSWY3DPEHPK3PXP\n,,note,Fake note,text,,0,,,,\n')
    expect(p.folders).toEqual(['Work', null])
    expect(p.items[0].login).toMatchObject({ username: 'ada', password: 'p3', totp: 'JBSWY3DPEHPK3PXP', uris: [{ uri: 'https://a.test' }, { uri: 'https://b.test' }] })
    expect(p.items[0].fields.map((f) => f.name)).toEqual(['Size', 'Colour'])
    expect(p.items[1]).toMatchObject({ type: NOTE, name: 'Fake note', notes: 'text' })
  })

  it('exports plain JSON and reads it back the same', async () => {
    const it = blankItem(LOGIN, { folderId: 'f' })
    it.name = 'Fake'
    it.login = { username: 'u', password: 'p', totp: '', uris: [{ uri: 'https://x.test', match: 3 }], passwordRevisionDate: null, passkeys: [], autofillOnPageLoad: null }
    it.fields = [{ name: 'k', value: 'v', type: HIDDEN, linkedId: null }]
    const text = exportPlain([it], [{ id: 'f', name: 'Folder' }])
    const back = await parseImport('x.json', text, open)
    expect(back.format).toBe('Bitwarden (JSON)')
    expect(back.folders).toEqual(['Folder'])
    expect(back.items[0]).toMatchObject({ name: 'Fake', login: { username: 'u', password: 'p', uris: [{ uri: 'https://x.test', match: 3 }] }, fields: it.fields })
  })

  it('password-protected export: needs the password, refuses a wrong one, opens with the right one', async () => {
    const plain = exportPlain([{ ...blankItem(NOTE), name: 'Secret note', notes: 'made up' }], [])
    const prot = await exportProtected(plain, 'Fake file pass 1', noArgon2)
    expect(prot).not.toContain('made up')
    await expect(parseImport('p.json', prot, open)).rejects.toBeInstanceOf(NeedPassword)
    await expect(parseImport('p.json', prot, { ...open, password: 'wrong' })).rejects.toThrow(/Wrong password/)
    const back = await parseImport('p.json', prot, { ...open, password: 'Fake file pass 1' })
    expect(back.items[0]).toMatchObject({ name: 'Secret note', notes: 'made up' })
  })

  it('an export encrypted with the account key opens only with it', async () => {
    const key = await newSymKey()
    const file = JSON.stringify({
      encrypted: true, encKeyValidation_DO_NOT_EDIT: await encryptText(key, 'check'),
      folders: [{ id: 'f', name: await encryptText(key, 'Encrypted folder') }],
      items: [{ type: 2, name: await encryptText(key, 'Enc note'), notes: await encryptText(key, 'body'), folderId: 'f', favorite: false, secureNote: { type: 0 } }],
    })
    const back = await parseImport('e.json', file, { ...open, accountKey: key })
    expect(back.folders).toEqual(['Encrypted folder'])
    expect(back.items[0]).toMatchObject({ name: 'Enc note', notes: 'body' })
    await expect(parseImport('e.json', file, { ...open, accountKey: await newSymKey() })).rejects.toThrow(/another account/)
  })

  it('tells what it is not', async () => {
    await expect(parseImport('x.csv', 'a,b\n1,2\n', open)).rejects.toThrow(/not a Bitwarden or Passwords export/)
  })
})
