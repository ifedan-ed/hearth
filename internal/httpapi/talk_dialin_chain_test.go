package httpapi_test

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hearth/internal/audit"
	"hearth/internal/config"
	"hearth/internal/talk"
)

// The dial-in proof (scripts/test-dialin.sh, which builds the images and
// sets the TEST_DIALIN_* variables; it runs on a test machine, never on
// the live server): Hearth with a real LiveKit, LiveKit's SIP service and
// its Redis, Hearth's dial-in agent and a phone (dialin/testdata/sipcall),
// each a container on the host's network. The phone dials the number,
// keys a wrong PIN and the right one; the organiser sees "Phone ···0001"
// waiting and lets them in; the phone is then in the meeting's call under
// its guest, and a tone each way proves the audio passes both ways. When
// the phone hangs up, it leaves the call.

func TestTalkDialInChain(t *testing.T) {
	images := map[string]string{}
	for _, k := range []string{"LIVEKIT", "SIP", "AGENT", "CALLER", "VALKEY"} {
		if images[k] = os.Getenv("TEST_DIALIN_" + k + "_IMAGE"); images[k] == "" {
			t.Skip("the dial-in proof runs from scripts/test-dialin.sh (TEST_DIALIN_*_IMAGE)")
		}
	}
	free := func(network string) int {
		if network == "udp" {
			c, err := net.ListenPacket("udp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			return c.LocalAddr().(*net.UDPAddr).Port
		}
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		return l.Addr().(*net.TCPAddr).Port
	}
	// Ports of this run, free now. The SIP service's audio takes a range:
	// twenty from a base drawn by the slot's own port.
	redisPort, lkPort, lkTCP, lkUDP, sipPort := free("tcp"), free("tcp"), free("tcp"), free("udp"), free("tcp")
	rtpBase := 40000 + (sipPort%500)*20
	redisPass := "dialin-proof-redis-password"
	run := func(name string, args ...string) {
		t.Helper()
		full := append([]string{"run", "-d", "--name", name, "--network", "host"}, args...)
		if out, err := exec.Command("docker", full...).CombinedOutput(); err != nil {
			t.Fatalf("docker run %s: %v: %s", name, err, out)
		}
		t.Cleanup(func() {
			if t.Failed() {
				out, _ := exec.Command("docker", "logs", "--tail", "80", name).CombinedOutput()
				t.Logf("%s's log:\n%s", name, out)
			}
			_ = exec.Command("docker", "rm", "-f", name).Run()
		})
	}
	tag := fmt.Sprintf("hearth-dialin-proof-%d", sipPort)
	run(tag+"-redis", images["VALKEY"], "valkey-server", "--bind", "127.0.0.1", "--port", fmt.Sprint(redisPort), "--requirepass", redisPass, "--save", "", "--appendonly", "no")

	// Hearth first: LiveKit's webhooks come to it.
	dir := t.TempDir()
	e := newEnv(t, func(c *config.Config) {
		c.Talk = config.Talk{Enabled: true, SealedCopyDefault: true,
			Calls: config.Calls{URL: fmt.Sprintf("ws://127.0.0.1:%d", lkPort), APIURL: fmt.Sprintf("http://127.0.0.1:%d", lkPort), Key: lkKey, Secret: lkSecret}}
	})
	lkConf := fmt.Sprintf(`port: %d
bind_addresses: [127.0.0.1]
rtc:
  tcp_port: %d
  udp_port: %d
  use_external_ip: false
  node_ip: 127.0.0.1
  enable_loopback_candidate: true
redis:
  address: 127.0.0.1:%d
  password: %s
webhook:
  api_key: %s
  urls: [%s/api/v1/talk/calls/hook]
room:
  empty_timeout: 30
  departure_timeout: 5
logging:
  level: info
`, lkPort, lkTCP, lkUDP, redisPort, redisPass, lkKey, e.base)
	if err := os.WriteFile(filepath.Join(dir, "livekit.yaml"), []byte(lkConf), 0o644); err != nil {
		t.Fatal(err)
	}
	run(tag+"-livekit", "-v", dir+":/conf:ro", "-e", "LIVEKIT_KEYS="+lkKey+": "+lkSecret, images["LIVEKIT"], "--config", "/conf/livekit.yaml")
	sipConf := fmt.Sprintf(`api_key: %s
api_secret: %s
ws_url: ws://127.0.0.1:%d
redis:
  address: 127.0.0.1:%d
  password: %s
sip_port: %d
rtp_port: %d-%d
use_external_ip: false
nat_1_to_1_ip: 127.0.0.1
logging:
  level: debug
`, lkKey, lkSecret, lkPort, redisPort, redisPass, sipPort, rtpBase, rtpBase+19)
	run(tag+"-sip", "-e", "SIP_CONFIG_BODY="+sipConf, images["SIP"])
	run(tag+"-agent", "-e", fmt.Sprintf("DIALIN_LISTEN=127.0.0.1:%d", free("tcp")), "-e", fmt.Sprintf("LIVEKIT_URL=ws://127.0.0.1:%d", lkPort),
		"-e", fmt.Sprintf("LIVEKIT_API_URL=http://127.0.0.1:%d", lkPort), "-e", "LIVEKIT_KEY="+lkKey, "-e", "LIVEKIT_SECRET="+lkSecret,
		"-e", "HEARTH_URL="+e.base, images["AGENT"])

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	// Dial-in set as an admin sets it (its first write to LiveKit may come
	// before LiveKit is up; the loop below waits for it).
	if _, err := e.app.Talk.SetDialIn(ctx, audit.Actor{}, talk.DialInSettings{Numbers: []talk.DialNumber{usNumber}, TrunkAddresses: []string{"127.0.0.1"}}); err != nil {
		t.Fatal(err)
	}
	// LiveKit up (its SIP service reachable through Redis): Hearth's
	// trunk and rule in it.
	for err := e.app.Talk.EnsureDialIn(ctx); err != nil; err = e.app.Talk.EnsureDialIn(ctx) {
		if ctx.Err() != nil {
			t.Fatalf("LiveKit's SIP settings not made: %v", err)
		}
		time.Sleep(time.Second)
	}

	a := newTalker(t, e, "olive")
	e.setProfile("olive", "Olive Organiser", "olive@example.org")
	m, err := e.app.Talk.CreateMeeting(ctx, a.p.User, "Standup", time.Now(), nil)
	if err != nil {
		t.Fatal(err)
	}
	meet := "/api/v1/talk/meet/" + m.Token
	pin := must(t, a.do("GET", meet, nil), 200).body["dialIn"].(map[string]any)["pin"].(string)
	// The meeting's call, started by the organiser's page: the phone's
	// listener in the call joins its room.
	j, err := e.app.Talk.MeetingCall(ctx, m.Token, talk.Visitor{User: a.p.User, Name: "Olive Organiser"}, false)
	if err != nil {
		t.Fatal(err)
	}
	caller := exec.CommandContext(ctx, "docker", "run", "--rm", "--name", tag+"-phone", "--network", "host", images["CALLER"],
		"-sip", fmt.Sprintf("127.0.0.1:%d", sipPort), "-to", usNumber.Number, "-from", "+15550100001", "-wrong", "000000000", "-pin", pin,
		"-lk", fmt.Sprintf("ws://127.0.0.1:%d", lkPort), "-key", lkKey, "-secret", lkSecret, "-room", fmt.Sprintf("hearth-call-%d", j.Call.ID), "-wait", "2m")
	var out strings.Builder
	caller.Stdout, caller.Stderr = &out, &out
	if err := caller.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", tag+"-phone").Run() })
	phoneDone := make(chan error, 1)
	go func() { phoneDone <- caller.Wait() }()

	// The phone waits in the lobby under its number's last digits.
	var who int64
	for who == 0 {
		select {
		case err := <-phoneDone:
			t.Fatalf("the phone stopped before it waited: %v\n%s", err, out.String())
		case <-ctx.Done():
			t.Fatalf("nobody waiting\n%s", out.String())
		case <-time.After(time.Second):
		}
		waiting, _ := must(t, a.do("GET", meet, nil), 200).body["waiting"].([]any)
		for _, w := range waiting {
			if w.(map[string]any)["name"] == "Phone ···0001" {
				who = int64(w.(map[string]any)["who"].(float64))
			}
		}
	}
	must(t, a.do("POST", meet+"/lobby", map[string]any{"who": []int64{who}, "admit": true}), 200)

	// In the call under its guest (LiveKit's webhook said so).
	inCall := func() bool {
		v := must(t, a.do("GET", meet, nil), 200).body
		c, _ := v["call"].(map[string]any)
		if c == nil {
			return false
		}
		people, _ := c["people"].([]any)
		for _, p := range people {
			if int64(p.(float64)) == who {
				return true
			}
		}
		return false
	}
	for !inCall() {
		select {
		case err := <-phoneDone:
			t.Fatalf("the phone stopped before it was in the call: %v\n%s", err, out.String())
		case <-ctx.Done():
			t.Fatalf("the phone never came into the call\n%s", out.String())
		case <-time.After(300 * time.Millisecond):
		}
	}
	// The audio both ways, then the phone hangs up.
	select {
	case err := <-phoneDone:
		if err != nil {
			t.Fatalf("the phone: %v\n%s", err, out.String())
		}
	case <-ctx.Done():
		t.Fatalf("the phone did not finish\n%s", out.String())
	}
	t.Logf("the phone:\n%s", out.String())
	for inCall() {
		select {
		case <-ctx.Done():
			t.Fatal("the phone hung up but is still in the call")
		case <-time.After(time.Second):
		}
	}
}
