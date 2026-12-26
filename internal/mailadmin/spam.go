package mailadmin

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"hearth/internal/audit"
	"hearth/internal/fault"
	"hearth/internal/mailprov"
)

// Spam, for everyone (Administration, Mailboxes, Spam): how easily the
// mail server calls a message spam, and the senders it refuses or always
// lets through for every mailbox. What one person blocks is theirs, in
// their Mail settings.
//
// The strength is the server's own score (x:SpamSettings scoreSpam). The
// lists are two of its lookup lists (x:MemoryLookupKey, whole addresses
// and domains), read by two rules of its spam filter that this page makes
// when the first sender is added (x:SpamRule and x:SpamTag, made once and
// then left as they are).

// SpamControl is the page: the strength and both lists.
type SpamControl struct {
	// Strength: off, lenient, normal, strict, or custom for a score of
	// another size, set through the management API.
	Strength string       `json:"strength" enum:"off,lenient,normal,strict,custom"`
	Score    float64      `json:"score"`
	Blocked  []SpamSender `json:"blocked"`
	Allowed  []SpamSender `json:"allowed"`
}

// SpamSender is an address, or a domain for all of its addresses.
type SpamSender struct {
	ID     string `json:"id"`
	Sender string `json:"sender"`
}

// The scores of the strengths: a message is spam from this score on. 5 is
// the server's own.
var spamScores = map[string]float64{"lenient": 8, "normal": 5, "strict": 3}

// The two lists on the server, and the tag each gives a message.
const (
	blockedList, allowedList = "hearth-blocked-senders", "hearth-allowed-senders"
	blockedTag, allowedTag   = "HEARTH_BLOCKED_SENDER", "HEARTH_ALLOWED_SENDER"
	allowedScore             = -10000
)

// spamParts are the filter's rules and tags for the lists. A blocked
// sender is refused. An allowed one is let through only when the message
// proves to come from it (DMARC, or SPF for the address it names):
// everybody can write anybody's address into a message.
var spamParts = []struct {
	object string
	value  map[string]any
}{
	{"x:SpamTag", map[string]any{"@type": "Reject", "tag": blockedTag}},
	{"x:SpamTag", map[string]any{"@type": "Score", "tag": allowedTag, "score": allowedScore}},
	{"x:SpamRule", spamRule(blockedTag, 18, listed(blockedList))},
	{"x:SpamRule", spamRule(allowedTag, 19, "("+listed(allowedList)+") && ($DMARC_POLICY_ALLOW || ($SPF_ALLOW && env_from.domain == from.domain))")},
}

func listed(list string) string {
	return "key_exists('" + list + "', from) || key_exists('" + list + "', from.domain)"
}

func spamRule(tag string, priority int, when string) map[string]any {
	return map[string]any{"@type": "Any", "name": tag, "description": "Hearth: Administration, Mailboxes, Spam", "enable": true, "priority": priority,
		"condition": map[string]any{"match": map[string]any{"0": map[string]any{"if": when, "then": "'" + tag + "'"}}, "else": "false"}}
}

type lookupJSON struct {
	ID  string `json:"id"`
	Key string `json:"key"`
}

// senders reads one list from its answer, by name.
func senders(raw json.RawMessage) ([]SpamSender, error) {
	var r struct{ List []lookupJSON }
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, err
	}
	out := []SpamSender{}
	for _, k := range r.List {
		out = append(out, SpamSender{ID: k.ID, Sender: k.Key})
	}
	slices.SortFunc(out, func(a, b SpamSender) int { return strings.Compare(a.Sender, b.Sender) })
	return out, nil
}

// Spam reads the strength and the lists.
func (s *Service) Spam(ctx context.Context) (SpamControl, error) {
	c, err := s.client()
	if err != nil {
		return SpamControl{}, err
	}
	list := func(id, name string) []mailprov.Invocation {
		return []mailprov.Invocation{
			{Method: "x:MemoryLookupKey/query", ID: id + "q", Args: map[string]any{"filter": map[string]any{"namespace": name}, "limit": maxSenders}},
			{Method: "x:MemoryLookupKey/get", ID: id, Args: map[string]any{"#ids": map[string]any{"resultOf": id + "q", "name": "x:MemoryLookupKey/query", "path": "/ids"},
				"properties": []string{"key"}}}}
	}
	calls := []mailprov.Invocation{{Method: "x:SpamSettings/get", ID: "s", Args: map[string]any{"ids": []string{"singleton"}, "properties": []string{"enable", "scoreSpam"}}}}
	r, err := c.Batch(ctx, append(append(calls, list("b", blockedList)...), list("a", allowedList)...)...)
	if err != nil {
		return SpamControl{}, s.refusal(ctx, err)
	}
	var set struct {
		List []struct {
			Enable bool    `json:"enable"`
			Score  float64 `json:"scoreSpam"`
		}
	}
	if err := json.Unmarshal(r["s"], &set); err != nil {
		return SpamControl{}, err
	}
	if len(set.List) != 1 {
		return SpamControl{}, errServer
	}
	out := SpamControl{Strength: "custom", Score: set.List[0].Score}
	for name, score := range spamScores {
		if score == out.Score {
			out.Strength = name
		}
	}
	if !set.List[0].Enable {
		out.Strength = "off"
	}
	if out.Blocked, err = senders(r["b"]); err != nil {
		return out, err
	}
	out.Allowed, err = senders(r["a"])
	return out, err
}

// SetSpamStrength sets how easily a message is called spam.
func (s *Service) SetSpamStrength(ctx context.Context, actor audit.Actor, strength string) error {
	c, err := s.client()
	if err != nil {
		return err
	}
	patch := map[string]any{"enable": strength != "off"}
	if strength != "off" {
		score, ok := spamScores[strength]
		if !ok {
			return fault.Invalid("strength", "Choose off, lenient, normal or strict")
		}
		patch["scoreSpam"] = score
	}
	r, err := c.Batch(ctx, mailprov.Invocation{Method: "x:SpamSettings/set", ID: "s", Args: map[string]any{"update": map[string]any{"singleton": patch}}})
	if err != nil {
		return s.refusal(ctx, err)
	}
	if err := s.record(ctx, actor, "spam.strength", "spam", map[string]any{"strength": strength}); err != nil {
		return err
	}
	if why := notApplied(r); why != "" {
		return fault.New(502, "mail_not_applied", why)
	}
	return nil
}

// maxSenders is how many senders each list holds: what the server gives
// in one answer.
const maxSenders = 500

// AddSpamSender puts a sender on the list of those refused (blocked) or
// always let through, for every mailbox.
func (s *Service) AddSpamSender(ctx context.Context, actor audit.Actor, sender string, blocked bool) error {
	c, err := s.client()
	if err != nil {
		return err
	}
	sender, err = asked(sender)
	if err != nil {
		return err
	}
	now, err := s.Spam(ctx)
	if err != nil {
		return err
	}
	list, other, on, op := blockedList, now.Allowed, now.Blocked, "spam.block"
	if !blocked {
		list, other, on, op = allowedList, now.Blocked, now.Allowed, "spam.allow"
	}
	same := func(x SpamSender) bool { return x.Sender == sender }
	if slices.ContainsFunc(on, same) {
		return errTaken
	}
	if slices.ContainsFunc(other, same) {
		return fault.Conflict("mail_sender_listed", "This sender is on the other list")
	}
	if len(on) >= maxSenders {
		return fault.Conflict("mail_list_full", "The list is full")
	}
	if blocked {
		_, domain, isAddress := strings.Cut(sender, "@")
		if !isAddress {
			domain = sender
		}
		if id, err := c.DomainID(ctx, domain); err != nil {
			return s.refusal(ctx, err)
		} else if id != "" && !isAddress {
			return fault.Invalid("sender", "That is this mail server's own domain")
		}
	}
	if err := s.spamRules(ctx, c); err != nil {
		return err
	}
	if _, err := s.create(ctx, c, "x:MemoryLookupKey/set", map[string]any{"namespace": list, "key": sender, "isGlobPattern": false}); err != nil {
		return err
	}
	return s.record(ctx, actor, op, sender, nil)
}

// spamRules makes the filter's rules and tags for the lists; the ones it
// has already stay as they are.
func (s *Service) spamRules(ctx context.Context, c *mailprov.Client) error {
	for _, p := range spamParts {
		err := c.Call(ctx, p.object+"/set", map[string]any{"create": map[string]any{"p": p.value}}, nil)
		var se *mailprov.SetError
		if err != nil && !(errors.As(err, &se) && se.Type == "primaryKeyViolation") {
			return s.refusal(ctx, err)
		}
	}
	return nil
}

// RemoveSpamSender takes a sender off its list.
func (s *Service) RemoveSpamSender(ctx context.Context, actor audit.Actor, id string) error {
	c, err := s.client()
	if err != nil {
		return err
	}
	now, err := s.Spam(ctx)
	if err != nil {
		return err
	}
	// Only an entry of these two lists: the server keeps others of its own.
	all := append(slices.Clone(now.Blocked), now.Allowed...)
	i := slices.IndexFunc(all, func(x SpamSender) bool { return x.ID == id })
	if i < 0 {
		return errNotFound
	}
	if err := c.Call(ctx, "x:MemoryLookupKey/set", map[string]any{"destroy": []string{id}}, nil); err != nil {
		return s.refusal(ctx, err)
	}
	return s.record(ctx, actor, "spam.unlist", all[i].Sender, nil)
}
