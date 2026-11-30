// The browser compile's file rules: a document reads its own folder and
// the folders under it, through the person's (or the share's) address,
// and nothing else, whatever path it builds.
import { describe, expect, it } from 'vitest'
import { fileURL, projectPath } from './access'

const files = { prefix: '/api/v1/files/content?path=', folder: '/Docs/CV' }
const share = { prefix: '/api/v1/public/tok/content?path=', folder: '/sub' }

describe('projectPath', () => {
  it('keeps plain paths inside the folder', () => {
    expect(projectPath('/img/a.png')).toBe('img/a.png')
    expect(projectPath('/./parts//one.typ')).toBe('parts/one.typ')
    expect(projectPath('/parts/../refs.bib')).toBe('refs.bib')
  })
  it('refuses climbing out, odd characters, schemes and hidden files', () => {
    for (const p of ['/../a.png', '/a/../../b.png', '/..', '/x\\..\\y.png', '/a\u0000.png', 'http://x/a.png',
      '/.ssh/id_rsa', '/a/.env', '']) {
      expect(projectPath(p), p).toBeNull()
    }
  })
  it('takes any kind of file inside the folder, the root being the folder', () => {
    expect(projectPath('/hello.wasm')).toBe('hello.wasm')
    expect(projectPath('/code/main.py')).toBe('code/main.py')
    // "/etc/passwd" is the folder's own etc/passwd, never the machine's.
    expect(projectPath('/etc/passwd')).toBe('etc/passwd')
  })
})

describe('fileURL', () => {
  it('reads through the person\'s file API inside the folder', () => {
    expect(fileURL(files, '/img/a b.png')).toBe('/api/v1/files/content?path=' + encodeURIComponent('/Docs/CV/img/a b.png'))
  })
  it('reads through the share\'s link for a visitor', () => {
    expect(fileURL(share, '/refs.bib')).toBe('/api/v1/public/tok/content?path=' + encodeURIComponent('/sub/refs.bib'))
  })
  it('reads nothing beside a file shared on its own', () => {
    expect(fileURL({ ...share, folder: null }, '/refs.bib')).toBeNull()
  })
  it('never builds an address outside the folder', () => {
    for (const p of ['/../Private/x.txt', '/../../other/a.png', '/%2e%2e/x.txt']) {
      const u = fileURL(files, p)
      if (u !== null) expect(decodeURIComponent(u.split('path=')[1]).startsWith('/Docs/CV/')).toBe(true)
    }
    // An encoded climb stays a name inside the folder (the API decodes the
    // query once; the path is then "%2e%2e", not "..").
    expect(decodeURIComponent(fileURL(files, '/%2e%2e/x.txt')!.split('path=')[1])).toBe('/Docs/CV/%2e%2e/x.txt')
  })
})
