/** after names one of the times a chat's messages stay, given in seconds. */
export function after(s: number): string {
  const [n, unit] = s < 86400 ? [s / 3600, 'hour'] : s < 604800 ? [s / 86400, 'day'] : [s / 604800, 'week']
  return `${n} ${unit}${n > 1 ? 's' : ''}`
}
