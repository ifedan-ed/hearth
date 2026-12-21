package sched

// LegacyBookingLinkForTest signs the previous release's four fields.
// An invitation already in someone's mailbox has no calendar object ID.
func (s *Service) LegacyBookingLinkForTest(organizer int64, uid, attendee string) string {
	t := answerToken{Organizer: organizer, UID: uid, Attendee: attendee, Expires: s.now().Add(linkLife).Unix()}
	return "/p/answer/" + s.sign(t) + "?answer=accept"
}
