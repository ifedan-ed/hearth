package talk

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"hearth/internal/audit"
	"hearth/internal/db"
	"hearth/internal/db/store"
	"hearth/internal/fault"
)

// The deployment's dial-in settings (dialin.go): the numbers callers dial
// and the telephone provider's signalling addresses, set by an admin in
// Administration > Talk and kept in the database (talk_dialin_settings),
// so dial-in starts and stops without a deploy. Neither is a secret: the
// numbers are printed on every invitation and the addresses are the
// provider's published ranges; the trunk is authenticated by address, so
// there is no password to keep.
//
// Meeting pages and invitations reuse them for dialCacheFor. After an
// admin saves, that process reads them afresh. Sync always reads the
// current row under lock, including the intent to remove a trunk.

// dialCacheFor is how long a read of the settings is used.
const dialCacheFor = 15 * time.Second

// Limits of the settings: enough for a deployment with numbers in
// several countries and a provider's ranges.
const (
	maxDialNumbers   = 10
	maxDialAddresses = 32
	maxDialLabel     = 40
)

// e164 is a phone number in international form: a plus and 8 to 15
// digits.
var e164 = regexp.MustCompile(`^\+[1-9][0-9]{7,14}$`)

// DialInSettings is the deployment's dial-in. No numbers: off.
type DialInSettings struct {
	Numbers        []DialNumber `json:"numbers" maxItems:"10" doc:"The numbers callers dial, in the order meetings show them"`
	TrunkAddresses []string     `json:"trunkAddresses" maxItems:"32" doc:"The telephone provider's signalling addresses (IPs or CIDR ranges): the only ones calls are taken from"`
}

// On says whether callers can dial in.
func (d DialInSettings) On() bool { return len(d.Numbers) > 0 }

// dialCache is the settings as last read and when.
type dialCache struct {
	mu  sync.Mutex
	at  time.Time
	set DialInSettings
}

// dialIn is the deployment's dial-in, read again when the last read is
// older than dialCacheFor. Off without calls: dial-in needs LiveKit.
func (s *Service) dialIn(ctx context.Context) (DialInSettings, error) {
	if s.d.LiveKit == nil {
		return DialInSettings{}, nil
	}
	s.dial.mu.Lock()
	defer s.dial.mu.Unlock()
	if !s.dial.at.IsZero() && time.Since(s.dial.at) < dialCacheFor {
		return s.dial.set, nil
	}
	set, err := loadDialIn(ctx, store.New(s.d.Pool))
	if err != nil {
		return DialInSettings{}, err
	}
	s.dial.set, s.dial.at = set, time.Now()
	return set, nil
}

// loadDialIn reads the settings row.
func loadDialIn(ctx context.Context, q *store.Queries) (DialInSettings, error) {
	row, err := q.TalkDialInSettings(ctx)
	if err != nil {
		return DialInSettings{}, err
	}
	return decodeDialIn(row.Numbers, row.TrunkAddresses)
}

func decodeDialIn(numbers []byte, addresses []string) (DialInSettings, error) {
	set := DialInSettings{Numbers: []DialNumber{}, TrunkAddresses: addresses}
	if err := json.Unmarshal(numbers, &set.Numbers); err != nil {
		return DialInSettings{}, fmt.Errorf("talk: dial-in numbers: %w", err)
	}
	if set.TrunkAddresses == nil {
		set.TrunkAddresses = []string{}
	}
	return set, nil
}

// DialInAdmin is what Administration > Talk shows: whether calls are set
// up (dial-in needs them) and the settings.
type DialInAdmin struct {
	Calls bool `json:"calls"`
	DialInSettings
}

// DialInFor is the settings as stored now, for the admins' page.
func (s *Service) DialInFor(ctx context.Context) (DialInAdmin, error) {
	set, err := loadDialIn(ctx, store.New(s.d.Pool))
	return DialInAdmin{Calls: s.CallsOn(), DialInSettings: set}, err
}

// SetDialIn stores the deployment's dial-in, both or neither of numbers
// and addresses, and writes the audit entry. LiveKit's SIP settings then
// follow at once (or are taken away when the numbers are emptied); if
// LiveKit cannot be reached the minute job (DialInSyncKind) catches up,
// so that is logged, not refused.
func (s *Service) SetDialIn(ctx context.Context, actor audit.Actor, in DialInSettings) (DialInSettings, error) {
	if !s.CallsOn() {
		return DialInSettings{}, fault.New(409, "talk_dialin_no_calls", "Calls are not set up on this server")
	}
	set, err := cleanDialIn(in)
	if err != nil {
		return DialInSettings{}, err
	}
	numbers, _ := json.Marshal(set.Numbers)
	err = db.InTx(ctx, s.d.Pool, func(q *store.Queries) error {
		if !set.On() {
			if err := q.TalkDisableDialIn(ctx); err != nil {
				return err
			}
		} else if err := q.TalkSetDialIn(ctx, store.TalkSetDialInParams{Numbers: numbers, TrunkAddresses: set.TrunkAddresses}); err != nil {
			return err
		}
		return audit.Record(ctx, q, actor, audit.TalkDialInSet, audit.Target{Type: "talk"}, map[string]any{
			"numbers": dialNumbers(set.Numbers), "trunkAddresses": set.TrunkAddresses})
	})
	if err != nil {
		return DialInSettings{}, err
	}
	s.dial.mu.Lock()
	// A second admin may have saved again since the commit.
	s.dial.at = time.Time{}
	s.dial.mu.Unlock()
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := s.EnsureDialIn(sctx); err != nil {
		s.d.Log.WarnContext(ctx, "talk: LiveKit's dial-in settings not written yet (the minute job tries again)", "err", err)
	}
	return set, nil
}

// cleanDialIn checks and tidies the settings: labels trimmed, numbers in
// E.164 and not twice, addresses as masked prefixes; both or neither.
func cleanDialIn(in DialInSettings) (DialInSettings, error) {
	out := DialInSettings{Numbers: []DialNumber{}, TrunkAddresses: []string{}}
	if len(in.Numbers) > maxDialNumbers {
		return out, fault.Invalid("talk_dialin_numbers", fmt.Sprintf("At most %d numbers", maxDialNumbers))
	}
	for _, n := range in.Numbers {
		label, number := strings.TrimSpace(n.Label), strings.ReplaceAll(strings.TrimSpace(n.Number), " ", "")
		if label == "" || utf8.RuneCountInString(label) > maxDialLabel || strings.IndexFunc(label, unicode.IsControl) >= 0 {
			return out, fault.Invalid("talk_dialin_label", fmt.Sprintf("Each number needs a label of at most %d characters", maxDialLabel))
		}
		if !e164.MatchString(number) {
			return out, fault.Invalid("talk_dialin_number", fmt.Sprintf("%q is not a number in international form, such as +15550100000", n.Number))
		}
		if slices.ContainsFunc(out.Numbers, func(d DialNumber) bool { return d.Number == number }) {
			return out, fault.Invalid("talk_dialin_number_twice", number+" is listed twice")
		}
		out.Numbers = append(out.Numbers, DialNumber{Label: label, Number: number})
	}
	if len(in.TrunkAddresses) > maxDialAddresses {
		return out, fault.Invalid("talk_dialin_addresses", fmt.Sprintf("At most %d addresses", maxDialAddresses))
	}
	for _, a := range in.TrunkAddresses {
		a = strings.TrimSpace(a)
		if a == "" {
			continue
		}
		p, err := netip.ParsePrefix(a)
		if err != nil {
			addr, aerr := netip.ParseAddr(a)
			if aerr != nil {
				return out, fault.Invalid("talk_dialin_address", fmt.Sprintf("%q is not an IP address or range", a))
			}
			p = netip.PrefixFrom(addr, addr.BitLen())
		}
		// A range of the whole internet would let anyone call in and
		// guess PINs; the addresses are the one gate before the PIN.
		if p.Bits() == 0 {
			return out, fault.Invalid("talk_dialin_address", "The provider's addresses, not the whole internet")
		}
		if s := p.Masked().String(); !slices.Contains(out.TrunkAddresses, s) {
			out.TrunkAddresses = append(out.TrunkAddresses, s)
		}
	}
	if len(out.Numbers) > 0 && len(out.TrunkAddresses) == 0 {
		return out, fault.Invalid("talk_dialin_addresses_needed", "Add the provider's signalling addresses too")
	}
	if len(out.Numbers) == 0 && len(out.TrunkAddresses) > 0 {
		return out, fault.Invalid("talk_dialin_numbers_needed", "Add a number too, or remove the addresses")
	}
	return out, nil
}
