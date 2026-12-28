// The document open in the editor written to Files now, before it is sent
// (screens/files/SendFile.tsx): the editor sends its last changes to the
// Office server (closing.ts), then Hearth has that server write the file.
// Its own chunk, fetched when something is sent.
import { api, ApiError } from '../../api/client'
import { sendChanges } from './closing'

export async function saveOpen(file: number) {
  if (!(await sendChanges())) throw new ApiError(0, 'office_not_saved', 'The latest changes could not be saved. Check your connection and try again')
  await api('POST', '/office/save', { file })
}
