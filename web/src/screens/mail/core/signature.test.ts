import { describe, expect, it } from 'vitest'
import { readSignature } from './signature'

describe('contact details from signatures', () => {
  it('a classic business signature after "-- "', () => {
    const text = 'Hi Dan,\n\nthe rollout plan is attached.\n\n-- \nLars Becker\nHead of Rollout | Contoso GmbH\nUnter den Linden 5\n10117 Berlin\nTel: +49 30 1234 5678\nwww.contoso.example\n'
    expect(readSignature(text, { name: 'Lars Becker', email: 'lars@contoso.example' })).toEqual({
      name: 'Lars Becker', phone: '+49 30 1234 5678', title: 'Head of Rollout', org: 'Contoso GmbH',
      address: 'Unter den Linden 5, 10117 Berlin', url: 'www.contoso.example',
    })
  })
  it('after a closing line, title and company on two lines, mobile label', () => {
    const text = 'Thanks for the quick turnaround.\n\nBest regards,\nKemi Adeyemi\nSenior Designer\nAdeyemi Studio\nM: 0803 555 0199\n'
    expect(readSignature(text, { name: null, email: 'kemi@studio.example' })).toMatchObject({
      name: 'Kemi Adeyemi', title: 'Senior Designer', org: 'Adeyemi Studio', phone: '0803 555 0199',
    })
  })
  it('"Title, Company Ltd" on one line and a UK postcode', () => {
    const text = 'See you then.\n\nKind regards\nPriya Raman\nAccount Manager, Vendor Solutions Ltd\n12 High Street\nOxford OX1 4AB\n+44 1865 000000'
    expect(readSignature(text, { name: 'Priya Raman', email: 'priya@vendor.example' })).toMatchObject({
      title: 'Account Manager', org: 'Vendor Solutions Ltd', address: '12 High Street, Oxford OX1 4AB', phone: '+44 1865 000000',
    })
  })
  it('a display name that differs from the signature name', () => {
    const text = 'Hi,\n\n-- \nTest Two\nHead of Rollout | Contoso GmbH\nTel: +49 30 1234 5678'
    expect(readSignature(text, { name: 'Tidings e2e test (temporary)', email: 't@x.example' })).toMatchObject({ name: 'Test Two', title: 'Head of Rollout', org: 'Contoso GmbH' })
  })
  it('nothing beyond a name gives nothing', () => {
    expect(readSignature('Cheers,\nAda', { name: 'Ada', email: 'ada@x.example' })).toBeNull()
    expect(readSignature('Just a short note without a signature.', { name: 'Ada', email: 'ada@x.example' })).toBeNull()
  })
  it('quoted signatures of others are not read', () => {
    const text = 'Sounds good.\n\nOn Mon, 23 Nov 2026, Lars wrote:\n> -- \n> Lars Becker\n> Tel: +49 30 1234 5678'
    expect(readSignature(text, { name: 'Ann', email: 'ann@x.example' })).toBeNull()
  })
  it('order numbers and dates are not phone numbers', () => {
    const text = 'Regards,\nCity Power\nInvoice 2026-114 dated 01/12/2026\nCustomer service'
    expect(readSignature(text, { name: 'City Power', email: 'billing@citypower.example' })?.phone ?? '').toBe('')
  })
})
