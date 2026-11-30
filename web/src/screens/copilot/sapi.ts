// The Copilot's settings API (internal/httpapi/copilot.go): the
// person's choices (model, image model, web search, voice, what it may
// reach), the admins' switches, what people may choose, default and title model, and the
// deployment's limits. Apart from the chat's API (capi.ts) on purpose:
// the settings sections then load without the chat's code, and the two
// share no chunk the first page would have to name. The two reads both
// need (the person's model, the list of models) are one line each in
// both files.
import { api, type Schemas } from '../../api/client'

export type Settings = Schemas['CopilotSettings']
export type AdminView = Schemas['CopilotAdminView']

export const sapi = {
  settings: () => api<Settings>('GET', '/me/copilot'),
  setModel: (model: string) => api<Settings>('PUT', '/me/copilot', { model }),
  setMine: (change: Schemas['CopilotChange']) => api<Settings>('PUT', '/me/copilot', change),
  speechModels: () => api<Schemas['ReaderModelsOutputBody']>('GET', '/reader/models'),
  models: () => api<Schemas['CopilotModelsOutputBody']>('GET', '/copilot/models'),
  admin: () => api<AdminView>('GET', '/admin/copilot'),
  setAdmin: (a: Schemas['CopilotAdmin']) => api<AdminView>('PUT', '/admin/copilot', a),
  setLimits: (limits: Record<string, number>) => api<AdminView>('PUT', '/admin/copilot/limits', { limits }),
  setTitleModel: (model: string) => api<AdminView>('PUT', '/admin/copilot/title-model', { model }),
  setWebSearch: (tool: string) => api<AdminView>('PUT', '/admin/copilot/web-search', { tool }),
  setImageModel: (model: string) => api<AdminView>('PUT', '/admin/copilot/image-model', { model }),
  setPeopleModels: (models: string[], imageModels: string[]) => api<AdminView>('PUT', '/admin/copilot/people-models', { models, imageModels }),
}
