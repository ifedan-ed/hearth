// Real records for the citation tests: public PubMed and WHO metadata.
import type { CSL } from '../../screens/references/rapi'

const n = (family: string, given: string) => ({ family, given })

export const genbank: CSL = {
  type: 'article-journal', title: 'GenBank', 'container-title': 'Nucleic Acids Research', 'container-title-short': 'Nucleic Acids Res',
  author: [n('Benson', 'Dennis A'), n('Cavanaugh', 'Mark'), n('Clark', 'Karen'), n('Karsch-Mizrachi', 'Ilene'), n('Lipman', 'David J'), n('Ostell', 'James'), n('Sayers', 'Eric W')],
  issued: { 'date-parts': [[2013, 1]] }, volume: '41', issue: 'Database issue', page: 'D36-42', DOI: '10.1093/nar/gks1195', PMID: '23193287',
}

export const bnt: CSL = {
  type: 'article-journal', title: 'Safety and Efficacy of the BNT162b2 mRNA Covid-19 Vaccine', 'container-title': 'The New England Journal of Medicine',
  'container-title-short': 'N Engl J Med',
  author: [n('Polack', 'Fernando P'), n('Thomas', 'Stephen J'), n('Kitchin', 'Nicholas'), n('Absalon', 'Judith'), n('Gurtman', 'Alejandra'), n('Lockhart', 'Stephen'), n('Perez', 'John L')],
  issued: { 'date-parts': [[2020, 12, 31]] }, volume: '383', issue: '27', page: '2603-2615', DOI: '10.1056/NEJMoa2034577', PMID: '33301246',
}

export const who: CSL = {
  type: 'book', title: 'Rheumatic fever and rheumatic heart disease', author: [{ literal: 'World Health Organization' }],
  publisher: 'World Health Organization', 'publisher-place': 'Geneva', issued: { 'date-parts': [[2004]] },
}
