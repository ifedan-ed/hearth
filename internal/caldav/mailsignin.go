package caldav

import "hearth/internal/auth"

// mailSignin says whether the request signed in with an app password
// made for a mail program (auth.ScopeMail): Hearth Mail's ActiveSync
// passing a phone's one password on. Only such a sign-in is shown what
// is there for phones: the home's order (defaultsFirst) and the
// scheduling of answers a phone files (pim.Put.MailProgram). Every other
// client (a calendar app with an ordinary app password, a browser) sees
// and gets exactly what it did before.
func mailSignin(req *request) bool { return auth.AppScope(req.ctx) == auth.ScopeMail }
