import { api, type Schemas, type User } from '../../api/client'

// allUsers is every account, read by pages of the most the server gives:
// for a choice among all of them.
export async function allUsers(): Promise<User[]> {
  const users: User[] = []
  for (;;) {
    const r = await api<Schemas['UsersListOutputBody']>('GET', `/admin/users?limit=200&offset=${users.length}`)
    users.push(...(r.users ?? []))
    if (!r.users?.length || users.length >= r.total) return users
  }
}
