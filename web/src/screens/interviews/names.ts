// bareName is a name without its title, for its initials.
export const bareName = (name: string) => name.replace(/^(dr|prof|mr|mrs|ms)\.?\s+/i, '')
