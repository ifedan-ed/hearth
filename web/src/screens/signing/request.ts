// Request signatures for a PDF, from wherever it is shown: whether it is
// offered, and the way there.
import { currentBoot } from '../../lib/boot'
import { isPDF } from '../../modules/pdf'
import { can, P, type Item } from '../files/fapi'

// requests: this person sends signing requests at all (the server has the
// PDF engine; a guest sends none).
export const requests = () => !!currentBoot()?.pdf && currentBoot()?.user?.kind !== 'guest'

// mayRequest: others are asked to sign what one may share (the server holds
// to it, internal/signing Create), and not what is encrypted end to end,
// which the server cannot read.
export const mayRequest = (it: Item) => requests() && !it.isDir && !it.crypt && !it.virus && isPDF(it.name) && can(it, P.share)

// requestHref is Request signatures with the file chosen. from is where the
// person was: Back, Send and Delete draft lead there again (lib/from.ts).
export const requestHref = (file: number, from = location.pathname + location.search) =>
  `/pdf/signing/new?${new URLSearchParams({ file: String(file), from })}`
