package tries

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/fault"
	"hearth/internal/kv"
	"hearth/internal/testenv"
)

var (
	errSaid = errors.New("wrong password")
	here    = netip.MustParseAddr("203.0.113.9")
)

// clock is a test clock the waits are judged by.
type clock struct{ t time.Time }

func (c *clock) now() time.Time       { return c.t }
func (c *clock) pass(d time.Duration) { c.t = c.t.Add(d) }
func newCounter(t *testing.T, perNet int) (*Counter, *clock) {
	c := New(testenv.Valkey(t), perNet, time.Hour)
	ck := &clock{t: time.Now()}
	c.SetClock(ck.now)
	return c, ck
}

// wrong makes one wrong try and returns what the caller would answer.
func wrong(t *testing.T, c *Counter, subject, device string, ip netip.Addr) error {
	t.Helper()
	tr, err := c.Begin(context.Background(), Password, subject, device, ip)
	if err != nil {
		return err
	}
	return tr.Wrong(context.Background(), errSaid)
}

// waitOf is the wait a refusal names, failing on anything else.
func waitOf(t *testing.T, err error) time.Duration {
	t.Helper()
	f, ok := fault.As(err)
	if !ok || f.Status != 429 || f.Code != "too_many_tries" {
		t.Fatalf("want too_many_tries, got %v", err)
	}
	return f.RetryAfter
}

func TestLadder(t *testing.T) {
	c, ck := newCounter(t, 1000)
	ctx := context.Background()
	acct := Account(7)
	// Two free.
	for i := 1; i <= 2; i++ {
		if err := wrong(t, c, acct, "", here); !errors.Is(err, errSaid) {
			t.Fatalf("try %d: %v", i, err)
		}
	}
	// The third earns a minute, said at once.
	if d := waitOf(t, wrong(t, c, acct, "", here)); d != time.Minute {
		t.Fatalf("third: %v", d)
	}
	// While it runs, even the right password waits, uncounted.
	if _, err := c.Begin(ctx, Password, acct, "", here); waitOf(t, err) > time.Minute {
		t.Fatal("wait grew while refused")
	}
	ck.pass(time.Minute)
	if d := waitOf(t, wrong(t, c, acct, "", here)); d != 5*time.Minute {
		t.Fatalf("fourth: %v", d)
	}
	ck.pass(5 * time.Minute)
	// The fifth closes the kind for a day.
	if d := waitOf(t, wrong(t, c, acct, "", here)); d != Closed {
		t.Fatalf("fifth: %v", d)
	}
	ck.pass(23 * time.Hour)
	if _, err := c.Begin(ctx, Password, acct, "", here); waitOf(t, err) != time.Hour {
		t.Fatalf("a day from the last try: %v", err)
	}
	// Other kinds have their own count.
	if _, err := c.Begin(ctx, TOTP, acct, "", here); err != nil {
		t.Fatalf("a code closed by passwords: %v", err)
	}
	// Never for good: the count lives a day from the last try, and the
	// wait as long, so after the day both are gone (Valkey expires the
	// count on its own clock; deleted here to stand for that).
	kvc := c.kv
	ms, _ := kvc.Do(ctx, kvc.B().Pttl().Key(kv.Prefix+"tries:password:"+acct).Build()).AsInt64()
	if left := time.Duration(ms) * time.Millisecond; left < Closed-time.Minute || left > Closed {
		t.Fatalf("count lives %v", left)
	}
	kvc.Do(ctx, kvc.B().Del().Key(kv.Prefix+"tries:password:"+acct).Build())
	ck.pass(time.Hour)
	tr, err := c.Begin(ctx, Password, acct, "", here)
	if err != nil {
		t.Fatalf("still closed after the day: %v", err)
	}
	tr.Right(ctx)
	for i := 1; i <= 2; i++ {
		if err := wrong(t, c, acct, "", here); !errors.Is(err, errSaid) {
			t.Fatalf("after a right answer, try %d not free: %v", i, err)
		}
	}
}

func TestWaitText(t *testing.T) {
	for d, want := range map[time.Duration]string{
		time.Second: "1 minute", time.Minute: "1 minute", 61 * time.Second: "2 minutes",
		5 * time.Minute: "5 minutes", 119 * time.Minute: "119 minutes", Closed: "24 hours",
	} {
		if got := TooMany(d).Message; got != "Too many tries. Wait "+want+"." {
			t.Errorf("%v: %q", d, got)
		}
	}
}

func TestGiveBack(t *testing.T) {
	c, _ := newCounter(t, 1000)
	ctx := context.Background()
	acct := Account(8)
	_ = wrong(t, c, acct, "", here)
	_ = wrong(t, c, acct, "", here)
	// Tries never judged (the database failed) are given back: the third
	// real wrong try is still the third.
	for i := 0; i < 5; i++ {
		tr, err := c.Begin(ctx, Password, acct, "", here)
		if err != nil {
			t.Fatalf("void %d refused: %v", i, err)
		}
		tr.Void(ctx)
	}
	if d := waitOf(t, wrong(t, c, acct, "", here)); d != time.Minute {
		t.Fatalf("after give-backs: %v", d)
	}
}

func TestBurstHeldToTheTop(t *testing.T) {
	c, _ := newCounter(t, 1000)
	ctx := context.Background()
	acct := Account(9)
	// Twenty tries sent at once: each takes its own number, and no more
	// than the top are ever judged.
	var mu sync.Mutex
	judged := 0
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if tr, err := c.Begin(ctx, Password, acct, "", here); err == nil {
				mu.Lock()
				judged++
				mu.Unlock()
				_ = tr.Wrong(ctx, errSaid)
			}
		}()
	}
	wg.Wait()
	if judged > int(strangerPassword.top) {
		t.Fatalf("%d tries judged, top %d", judged, strangerPassword.top)
	}
}

// TestRightBurstPasses: right answers sent at one moment, more than the
// ladder has places, all pass, and leave no count behind.
func TestRightBurstPasses(t *testing.T) {
	c, _ := newCounter(t, 1000)
	ctx := context.Background()
	acct := Account(10)
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			tr, err := c.Begin(ctx, AppPassword, acct, "", here)
			if err != nil {
				t.Errorf("a right try refused: %v", err)
				return
			}
			time.Sleep(30 * time.Millisecond) // the hash
			tr.Right(ctx)
		})
	}
	wg.Wait()
	if n, err := c.kv.Do(ctx, c.kv.B().Exists().Key(kv.Prefix+"tries:"+AppPassword+":"+acct).Build()).AsInt64(); err != nil || n != 0 {
		t.Fatalf("a count left behind: %d %v", n, err)
	}
}

// TestBurstHeldToTheNetwork: tries sent together under many names are held
// to the network's ceiling before their passwords are judged; one that was
// right or never judged gives its place back, also when its request has
// ended, and leaves no count behind.
func TestBurstHeldToTheNetwork(t *testing.T) {
	c, _ := newCounter(t, 5)
	ctx := context.Background()
	begin := func(i int) (*Try, error) {
		return c.Begin(ctx, Password, Unknown("name"+strconv.Itoa(i)), "", here)
	}
	var open []*Try
	for i := range 20 {
		if tr, err := begin(i); err == nil {
			open = append(open, tr)
		} else if d := waitOf(t, err); d <= 0 || d > time.Hour {
			t.Fatalf("wait %v", d)
		}
	}
	if len(open) != 5 {
		t.Fatalf("%d tries judged at once, ceiling 5", len(open))
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	open[0].Right(gone)
	open[1].Void(ctx)
	for i := 20; i < 22; i++ {
		tr, err := begin(i)
		if err != nil {
			t.Fatalf("a place given back is not free: %v", err)
		}
		open = append(open, tr)
	}
	if _, err := begin(22); err == nil {
		t.Fatal("more places than were given back")
	}
	for _, tr := range open[2:] {
		tr.Void(ctx)
	}
	if n, err := c.kv.Do(ctx, c.kv.B().Exists().Key(kv.Prefix+"tries-net:"+Network(here)).Build()).AsInt64(); err != nil || n != 0 {
		t.Fatalf("a count left behind: %d %v", n, err)
	}
	// A wrong one stays counted, once.
	for i := range 5 {
		if err := wrong(t, c, Account(int64(100+i)), "", here); !errors.Is(err, errSaid) {
			t.Fatalf("wrong try %d: %v", i+1, err)
		}
	}
	if _, err := begin(23); err == nil {
		t.Fatal("five wrong tries did not close the network")
	}
}

func TestUnknownAccountsLookTheSame(t *testing.T) {
	c, _ := newCounter(t, 1000)
	// A login that matches no account is counted under the login, by the
	// same ladder and the same words.
	var real, none []string
	for i := 0; i < 5; i++ {
		real = append(real, msg(wrong(t, c, Account(10), "", here)))
		none = append(none, msg(wrong(t, c, Unknown(" Nobody "), "", here)))
	}
	if strings.Join(real, "|") != strings.Join(none, "|") {
		t.Fatalf("answers differ:\n%v\n%v", real, none)
	}
}

func msg(err error) string {
	if f, ok := fault.As(err); ok {
		return f.Message
	}
	return err.Error()
}

func TestKnownDevice(t *testing.T) {
	c, ck := newCounter(t, 1000)
	ctx := context.Background()
	acct := Account(11)
	// A stranger closes the password for a day...
	for i := 0; i < 5; i++ {
		_ = wrong(t, c, acct, "", here)
		ck.pass(5 * time.Minute)
	}
	if _, err := c.Begin(ctx, Password, acct, "", here); err == nil {
		t.Fatal("stranger not closed")
	}
	// ...and the owner's known device still signs in.
	tr, err := c.Begin(ctx, Password, acct, "dev-a", here)
	if err != nil {
		t.Fatalf("known device held back by a stranger: %v", err)
	}
	tr.Right(ctx)
	// The owner's success lifts nothing for the stranger.
	if _, err := c.Begin(ctx, Password, acct, "", here); err == nil {
		t.Fatal("owner's sign-in opened the stranger's count")
	}
	// The known device's own ladder: four free, then 1, 5, 15 minutes,
	// 1 and 4 hours, closed at the tenth.
	want := []time.Duration{0, 0, 0, 0, time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour, 4 * time.Hour, Closed}
	for i, w := range want {
		err := wrong(t, c, acct, "dev-a", here)
		if w == 0 {
			if !errors.Is(err, errSaid) {
				t.Fatalf("known try %d: %v", i+1, err)
			}
			continue
		}
		if d := waitOf(t, err); d != w {
			t.Fatalf("known try %d: %v, want %v", i+1, d, w)
		}
		ck.pass(w)
	}
	// Another known device of the same account is apart.
	if _, err := c.Begin(ctx, Password, acct, "dev-b", here); err != nil {
		t.Fatalf("one device closed another: %v", err)
	}
}

func TestNetworkCeiling(t *testing.T) {
	c, _ := newCounter(t, 3)
	ctx := context.Background()
	// Three wrong tries from one /64, on three accounts...
	for i, ip := range []string{"2001:db8:1:2::1", "2001:db8:1:2:ffff::9", "2001:db8:1:2::77"} {
		if err := wrong(t, c, Account(int64(20+i)), "", netip.MustParseAddr(ip)); !errors.Is(err, errSaid) {
			t.Fatalf("try %d: %v", i, err)
		}
	}
	// ...close that network for a fourth account, for about the window.
	d := waitOf(t, wrong(t, c, Account(30), "", netip.MustParseAddr("2001:db8:1:2::abcd")))
	if d <= 50*time.Minute || d > time.Hour {
		t.Fatalf("network wait %v", d)
	}
	// Another /64 and another IPv4 address are open.
	if _, err := c.Begin(ctx, Password, Account(30), "", netip.MustParseAddr("2001:db8:1:3::1")); err != nil {
		t.Fatalf("another /64: %v", err)
	}
	if _, err := c.Begin(ctx, Password, Account(30), "", here); err != nil {
		t.Fatalf("an IPv4 address: %v", err)
	}
	// A known device on the closed network is not held back by it.
	if _, err := c.Begin(ctx, Password, Account(20), "dev", netip.MustParseAddr("2001:db8:1:2::1")); err != nil {
		t.Fatalf("known device held back by its network: %v", err)
	}
	// A network-only try (a passkey) is held back too.
	if _, err := c.Begin(ctx, Passkey, "", "", netip.MustParseAddr("2001:db8:1:2::1")); err == nil {
		t.Fatal("passkey try not held back")
	}
}

func TestForget(t *testing.T) {
	c, _ := newCounter(t, 1000)
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		_ = wrong(t, c, Account(40), "", here)
	}
	if err := c.Forget(ctx, Account(40), Password, TOTP); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Begin(ctx, Password, Account(40), "", here); err != nil {
		t.Fatalf("still closed after a new password: %v", err)
	}
}

// TestForgetAll: an admin's "Clear sign-in waits" lifts every count and
// wait of the account, of every kind and on every known device, and
// leaves another account's (one whose id merely starts the same) alone.
func TestForgetAll(t *testing.T) {
	c, _ := newCounter(t, 1000)
	ctx := context.Background()
	closeKind := func(kind, subject, device string) {
		for i := 0; i < 12; i++ {
			tr, err := c.Begin(ctx, kind, subject, device, here)
			if err != nil {
				return // closed
			}
			_ = tr.Wrong(ctx, errSaid)
		}
		t.Fatalf("%s for %s never closed", kind, subject)
	}
	closeKind(Password, Account(4170), "")
	closeKind(Password, Account(4170), "phone")
	closeKind(AppPassword, Account(4170), "")
	closeKind(TOTP, Account(4170), "")
	closeKind(Password, Account(41700), "")

	n, err := c.ForgetAll(ctx, Account(4170))
	if err != nil {
		t.Fatal(err)
	}
	if n != 4 {
		t.Fatalf("cleared %d counts, want 4", n)
	}
	for _, tc := range []struct{ kind, device string }{{Password, ""}, {Password, "phone"}, {AppPassword, ""}, {TOTP, ""}} {
		if _, err := c.Begin(ctx, tc.kind, Account(4170), tc.device, here); err != nil {
			t.Fatalf("%s/%q still held back after ForgetAll: %v", tc.kind, tc.device, err)
		}
	}
	if _, err := c.Begin(ctx, Password, Account(41700), "", here); err == nil {
		t.Fatal("another account's wait was cleared too")
	}
	if n, err := c.ForgetAll(ctx, ""); n != 0 || err != nil {
		t.Fatalf("empty subject: %d, %v", n, err)
	}
}

func TestValkeyDownRefuses(t *testing.T) {
	testenv.Valkey(t)
	kvc, err := kv.Open(context.Background(), os.Getenv("TEST_VALKEY_URL"))
	if err != nil {
		t.Fatal(err)
	}
	kvc.Close()
	c := New(kvc, 1000, time.Hour)
	for _, subject := range []string{Account(50), ""} {
		if _, err := c.Begin(context.Background(), Password, subject, "", here); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("subject %q: let through without Valkey: %v", subject, err)
		}
	}
}

// TestCodeLadders: codes climb shorter ladders than passwords, a
// stranger's 1 free, 1 minute, a day at the 3rd; a known device's 2 free,
// 1 and 5 minutes, a day at the 5th.
func TestCodeLadders(t *testing.T) {
	c, ck := newCounter(t, 1000)
	for _, tc := range []struct {
		kind, device string
		want         []time.Duration
	}{
		{TOTP, "", []time.Duration{0, time.Minute, Closed}},
		{BackupCode, "", []time.Duration{0, time.Minute, Closed}},
		{EmailCode, "", []time.Duration{0, time.Minute, Closed}},
		{SignCode, "", []time.Duration{0, time.Minute, Closed}},
		{TOTP, "dev", []time.Duration{0, 0, time.Minute, 5 * time.Minute, Closed}},
		{AppPassword, "", []time.Duration{0, 0, time.Minute, 5 * time.Minute, Closed}},
	} {
		for i, w := range tc.want {
			tr, err := c.Begin(context.Background(), tc.kind, Account(60), tc.device, here)
			if err != nil {
				t.Fatalf("%s %q try %d refused: %v", tc.kind, tc.device, i+1, err)
			}
			err = tr.Wrong(context.Background(), errSaid)
			if w == 0 {
				if !errors.Is(err, errSaid) {
					t.Fatalf("%s %q try %d: %v", tc.kind, tc.device, i+1, err)
				}
				continue
			}
			if d := waitOf(t, err); d != w {
				t.Fatalf("%s %q try %d: %v, want %v", tc.kind, tc.device, i+1, d, w)
			}
			ck.pass(w)
		}
	}
}

func TestUnknownIsOneNameAnyCase(t *testing.T) {
	if Unknown("Ada@Example.org ") != Unknown("ada@example.org") || strings.Contains(Unknown("ada"), "ada") {
		t.Fatal("unknown names not normalised and hashed")
	}
}

// TestLinkPerNetwork: a link's password is counted per link and network.
// A stranger's wrong tries hold back that stranger's network only, never
// the visitors elsewhere the link was sent to (review 2026-12-15); a right
// answer clears only its own network's count. All networks' wrong tries
// together close the link to everyone at LinkCeiling, against guessing
// spread over many networks.
func TestLinkPerNetwork(t *testing.T) {
	c, ck := newCounter(t, 1_000_000)
	ctx := context.Background()
	link := "pl:tok" + strings.ReplaceAll(t.Name(), "/", "")
	stranger, visitor := netip.MustParseAddr("198.51.100.20"), netip.MustParseAddr("192.0.2.30")
	wrongLink := func(ip netip.Addr) error {
		tr, err := c.BeginLink(ctx, link, ip)
		if err != nil {
			return err
		}
		return tr.Wrong(ctx, errSaid)
	}
	for i := 1; i <= 2; i++ {
		if err := wrongLink(stranger); !errors.Is(err, errSaid) {
			t.Fatalf("try %d: %v", i, err)
		}
	}
	if d := waitOf(t, wrongLink(stranger)); d != time.Minute {
		t.Fatalf("third: %v", d)
	}
	if _, err := c.BeginLink(ctx, link, stranger); waitOf(t, err) > time.Minute {
		t.Fatal("the stranger's wait grew while refused")
	}
	// The visitor elsewhere opens it at once, and a right answer there
	// leaves the stranger's wait as it is.
	tr, err := c.BeginLink(ctx, link, visitor)
	if err != nil {
		t.Fatalf("a visitor locked out by a stranger: %v", err)
	}
	tr.Right(ctx)
	if _, err := c.BeginLink(ctx, link, stranger); err == nil {
		t.Fatal("a visitor's right answer lifted the stranger's wait")
	}
	// Another link is not touched at all.
	if _, err := c.BeginLink(ctx, link+"x", stranger); err != nil {
		t.Fatalf("another link held back: %v", err)
	}
	// Many networks together: at the ceiling every stranger waits,
	// whatever network they come from, for about the day.
	ck.pass(time.Hour)
	for i := 3; i < LinkCeiling; i++ {
		ip := netip.AddrFrom4([4]byte{10, byte(i >> 8), byte(i), 1})
		if err := wrongLink(ip); !errors.Is(err, errSaid) {
			t.Fatalf("network %d: %v", i, err)
		}
	}
	d := waitOf(t, func() error { _, err := c.BeginLink(ctx, link, netip.MustParseAddr("203.0.113.200")); return err }())
	if d <= Closed-time.Hour || d > Closed {
		t.Fatalf("ceiling wait %v", d)
	}
}
