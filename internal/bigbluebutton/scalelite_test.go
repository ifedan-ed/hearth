package bigbluebutton

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestRealScalelite runs the connector through a real Scalelite with two
// stand-in servers behind it: scripts/test-scalelite.sh starts everything
// and runs this. The stand-ins are BigBlueButton's answers to the calls
// Scalelite passes on; this process also stands before Scalelite as the
// HTTPS proxy it wants.
func TestRealScalelite(t *testing.T) {
	inner := os.Getenv("SCALELITE_URL")
	if inner == "" {
		t.Skip("scripts/test-scalelite.sh runs it")
	}
	const balancer = "class.example.org"
	// Ruby reads the authorities it trusts once, so the script makes the
	// certificate before Scalelite starts.
	folder := os.Getenv("SCALELITE_CA")
	pair, err := tls.LoadX509KeyPair(filepath.Join(folder, "ca.pem"), filepath.Join(folder, "key.pem"))
	if err != nil {
		t.Fatal(err)
	}
	ca, err := os.ReadFile(filepath.Join(folder, "ca.pem"))
	if err != nil {
		t.Fatal(err)
	}
	target, err := url.Parse(inner)
	if err != nil {
		t.Fatal(err)
	}
	front := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(target)
		r.Out.Host = r.In.Host
		r.Out.Header.Set("X-Forwarded-Proto", "https")
	}}
	pool := &servers{t: t, rooms: map[string]string{}}
	listener, err := tls.Listen("tcp", ":443", &tls.Config{Certificates: []tls.Certificate{pair}})
	if err != nil {
		t.Fatal(err)
	}
	web := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host == balancer {
			front.ServeHTTP(w, r)
			return
		}
		pool.ServeHTTP(w, r)
	})}
	go func() { _ = web.Serve(listener) }()
	t.Cleanup(func() { web.Close() })

	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(ca)
	c, err := NewWithRoots("https://"+balancer, os.Getenv("SCALELITE_SECRET"), roots)
	if err != nil {
		t.Fatal(err)
	}
	c.http.Transport.(*http.Transport).DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, network, "127.0.0.1:443")
	}
	c.SetJoinHosts([]string{"*.example.net"}, "hearth.example.org")
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()

	// The poller finds the servers up; until then none is free.
	busy := false
	for {
		_, err := c.Check(ctx)
		if err == nil {
			break
		}
		if busy = busy || Busy(err); ctx.Err() != nil {
			t.Fatal("Scalelite never took a meeting", err)
		}
		time.Sleep(time.Second)
	}
	t.Log("told apart as busy while no server was up:", busy)

	seen := map[string]bool{}
	for i := range 4 {
		room := NewRoomID()
		s, err := c.EnsureRoom(ctx, room, "Réview & plan", "", 10, i == 0, time.Now().Add(time.Hour), 0)
		if err != nil {
			t.Fatal(err)
		}
		if again, found, err := c.Lookup(ctx, room); err != nil || !found || again.ID != s.ID {
			t.Fatal("not found again", err)
		}
		link, err := c.JoinURL(ctx, s, "visitor", "Ada Obi & Co", i == 0)
		if err != nil {
			t.Fatal(err)
		}
		u, _ := url.Parse(link)
		if u.Host != pool.on(room) {
			t.Fatal("sent to a server the meeting is not on", u.Host)
		}
		seen[u.Host] = true
		if i > 1 {
			if err := c.End(ctx, room); err != nil {
				t.Fatal(err)
			}
			if _, found, err := c.Lookup(ctx, room); err != nil || found {
				t.Fatal("still there", err)
			}
		}
	}
	if len(seen) != 2 {
		t.Fatal("meetings went to", seen)
	}
	c.SetJoinHosts([]string{"bbb1.example.net"}, "")
	refused := false
	for range 4 {
		if _, err := c.Check(ctx); err != nil {
			refused = refused || strings.Contains(err.Error(), "bbb2.example.net")
		}
	}
	if !refused {
		t.Fatal("the missing server was not named")
	}

	// A recording as a server hands it over, imported by Scalelite.
	const video = "a video made on one of the servers"
	id := sessionID
	meta := `<recording><id>` + id + `</id><state>available</state><published>true</published><start_time>1798040000000</start_time><end_time>1798040180000</end_time>` +
		`<participants>2</participants><meeting id="` + id + `" externalId="` + roomID + `" name="Review" breakout="false"/><playback><format>video</format><link>https://bbb1.example.net/playback/video/` + id +
		`/</link><duration>176000</duration><size>3</size></playback><meta><meetingId>` + roomID + `</meetingId><meetingName>Review</meetingName></meta></recording>`
	var out bytes.Buffer
	w := tar.NewWriter(&out)
	for name, body := range map[string]string{"metadata.xml": meta, videoFile: video} {
		if err := w.WriteHeader(&tar.Header{Name: "video/" + id + "/" + name, Mode: 0o644, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(w, body)
	}
	w.Close()
	spool := filepath.Join(os.Getenv("SCALELITE_SPOOL"), id+".tar")
	if err := os.WriteFile(spool+".part", out.Bytes(), 0o666); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(spool+".part", spool); err != nil {
		t.Fatal(err)
	}
	for {
		list, err := c.recordings(ctx, []string{roomID, NewRoomID()})
		if err != nil {
			t.Fatal(err)
		}
		if len(list) == 1 && list[0].ID == id {
			break
		}
		time.Sleep(time.Second)
	}
	body, size, err := c.download(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(body)
	body.Close()
	if string(raw) != video {
		t.Fatalf("%d bytes announced, got %q", size, raw)
	}
	// Protected, nobody without the secret gets it.
	res, err := c.file(ctx, "/video/"+id+"/"+videoFile, nil)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if protected := os.Getenv("SCALELITE_PROTECTED") == "true"; (res.StatusCode == http.StatusNotFound) != protected {
		t.Fatal("protected", protected, "answered", res.StatusCode)
	}
	for range 2 {
		if err := c.deleteRecording(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	if list, err := c.recordings(ctx, []string{roomID}); err != nil || len(list) != 0 {
		t.Fatal("not deleted", list, err)
	}
}

// servers are the BigBlueButton stand-ins behind the real Scalelite.
type servers struct {
	t     *testing.T
	mu    sync.Mutex
	rooms map[string]string
}

func (s *servers) on(room string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rooms[room]
}

func (s *servers) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	action := strings.TrimPrefix(r.URL.Path, "/bigbluebutton/api/")
	raw, checksum, _ := strings.Cut(r.URL.RawQuery, "checksum=")
	raw = strings.TrimSuffix(raw, "&")
	if checksum != fmt.Sprintf("%x", sha256.Sum256([]byte(action+raw+"secret-of-"+r.Host))) {
		s.t.Errorf("%s: wrongly signed %s", r.Host, action)
	}
	q, _ := url.ParseQuery(raw)
	room := q.Get("meetingID")
	internal := func() string {
		return fmt.Sprintf("%x-1715261728123", sha256.Sum256([]byte(room)))[:40] + "-1715261728123"
	}
	info := "<meetingID>" + room + "</meetingID><internalMeetingID>" + internal() + "</internalMeetingID><createTime>1715261728123</createTime>"
	there := s.rooms[room] == r.Host
	switch action {
	case "": // the poller asks for the version
		respond(w, success+"<version>2.0</version><apiVersion>2.0</apiVersion><bbbVersion>4.0.3</bbbVersion>")
	case "getMeetings":
		list := ""
		for room, host := range s.rooms {
			if host == r.Host {
				list += "<meeting><meetingID>" + room + "</meetingID><createTime>1715261728123</createTime><participantCount>1</participantCount><moderatorCount>0</moderatorCount><videoCount>0</videoCount><isBreakout>false</isBreakout></meeting>"
			}
		}
		respond(w, success+"<meetings>"+list+"</meetings>")
	case "create":
		if q.Get("guestPolicy") != "ALWAYS_ACCEPT" || q.Get("allowRequestsWithoutSession") != "true" || q.Get("record") == "" {
			s.t.Error("the room's policy did not come through", raw)
		}
		s.rooms[room] = r.Host
		respond(w, success+info)
	case "getMeetingInfo", "isMeetingRunning", "end", "join":
		if !there {
			respond(w, missing+"<message>none</message>")
			return
		}
		switch action {
		case "end":
			delete(s.rooms, room)
			respond(w, success)
		case "join":
			if q.Get("redirect") != "false" || q.Get("fullName") == "" {
				s.t.Error("the join did not come through")
			}
			respond(w, joinReply(internal(), "browser", "https://"+r.Host+"/html5client/?sessionToken=browser"))
		default:
			respond(w, success+info+"<running>true</running>")
		}
	default:
		s.t.Error("unexpected call", action)
	}
}
