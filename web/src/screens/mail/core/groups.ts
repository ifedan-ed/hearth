/** Date buckets for the list's section headers. */
export type Bucket = 'Today' | 'Yesterday' | 'This week' | 'This month' | 'Earlier'

export function bucketOf(iso: string, now: Date = new Date()): Bucket {
  const d = new Date(iso)
  const today = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime()
  const t = d.getTime()
  if (t >= today) return 'Today'
  if (t >= today - 86400000) return 'Yesterday'
  if (t >= today - 6 * 86400000) return 'This week'
  if (d.getFullYear() === now.getFullYear() && d.getMonth() === now.getMonth()) return 'This month'
  return 'Earlier'
}
