// guestMark follows a guest's name wherever a call shows it: a meeting's
// guest types their own name, which may be somebody's here. Told by who
// the server says they are (a guest's id is negative), never by the name.
export const guestMark = (who: string | number) => (Number(who) < 0 ? ' (guest)' : '')
