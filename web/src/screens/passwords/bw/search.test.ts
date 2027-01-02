// Search over decrypted items: every word, any field, accents ignored,
// names first; hidden custom fields are not searched.
import { describe, expect, it } from 'vitest'
import { blankItem, CARD, HIDDEN, LOGIN } from './model'
import { search } from './search'

const login = (name: string, user: string, uri: string) => {
  const it = blankItem(LOGIN)
  it.id = name
  it.name = name
  it.login = { username: user, password: 'secret-word', totp: '', uris: [{ uri, match: null }], passwordRevisionDate: null, passkeys: [], autofillOnPageLoad: null }
  return it
}

describe('search', () => {
  const card = blankItem(CARD)
  card.id = 'card'
  card.name = 'Fake card'
  card.card = { cardholderName: 'Zoë Example', brand: 'Visa', number: '4111111111114242', expMonth: '', expYear: '', code: '' }
  const a = login('Mail', 'ada@example.test', 'https://mail.example.test')
  const b = login('Old mail server', 'bob', 'https://imap.example.test')
  b.fields = [{ name: 'note', value: 'hiddenword', type: HIDDEN, linkedId: null }]
  const items = [b, a, card]
  it('matches every word in any field, names first', () => {
    expect(search(items, 'mail').map((i) => i.id)).toEqual(['Mail', 'Old mail server'])
    expect(search(items, 'example ada').map((i) => i.id)).toEqual(['Mail'])
    expect(search(items, 'zoe visa').map((i) => i.id)).toEqual(['card'])
    // A card by the last four digits the list shows, not by the others.
    expect(search(items, '4242').map((i) => i.id)).toEqual(['card'])
    expect(search(items, '4111')).toEqual([])
  })
  it('does not search passwords or hidden fields', () => {
    expect(search(items, 'secret-word')).toEqual([])
    expect(search(items, 'hiddenword')).toEqual([])
  })
  it('an empty term keeps everything', () => {
    expect(search(items, '  ')).toHaveLength(3)
  })
})
