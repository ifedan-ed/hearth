// Spelling and grammar's requests (hearth-proofing): the languages and a
// check of a piece of text, by Hearth's own LanguageTool through Hearth's
// API (internal/proofing). The text goes nowhere else.
import { api, type Schemas } from '../../../api/client'
import { str, unknownOp, type Handler } from './handler'

export const handle: Handler = async (op, args) => {
  switch (op) {
    case 'languages':
      return (await api<{ languages: Schemas['ProofingLanguage'][] }>('GET', '/office/proofing/languages')).languages
    case 'check':
      return api<Schemas['ProofingResult']>('POST', '/office/proofing/check', { text: str(args.text), language: str(args.language) || 'auto' })
  }
  return unknownOp(op)
}
