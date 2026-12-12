// The addresses of a public link's API (/api/v1/public/<token>/...), for
// the link's page (Public.tsx) and its notebook view (Notebook.tsx).
export const base = (token: string) => `/api/v1/public/${encodeURIComponent(token)}`
export const contentURL = (token: string, path: string, download = false) =>
  `${base(token)}/content?path=${encodeURIComponent(path)}${download ? '&download=true' : ''}`
