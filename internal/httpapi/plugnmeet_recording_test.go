package httpapi_test

import (
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"hearth/internal/audit"
	"hearth/internal/config"
	"hearth/internal/db/store"
	"hearth/internal/files"
	"hearth/internal/plugnmeet"
)

// TestPlugNmeetRecording runs a meeting's recording through Hearth with a
// stand-in plugNmeet server: the organiser allows recording (the room is
// created with it), the provider's signed recording_proceeded names the
// file, the job downloads it by download token into the organiser's
// Files under Recordings, tells them, lists it on the meeting and deletes
// it on the provider. A recording only the provider's list shows (its
// notification lost) is fetched too; a refused download is tried again
// later; neither the download token nor the secret reaches a log.
func TestPlugNmeetRecording(t *testing.T) {
	const title = "Case review"
	video := bytes.Repeat([]byte("\x00\x00\x00\x18ftypmp42 recording "), 4096)
	cfg := config.PlugNmeet{Key: "test-provider-key", Secret: strings.Repeat("y", 32), RootCAs: x509.NewCertPool(), Recording: true}
	var mu sync.Mutex
	var allowed, active, refuse bool
	listed := map[string]bool{} // recordings the provider still has
	deleted := map[string]int{}
	downloads := 0
	provider := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if strings.HasPrefix(r.URL.Path, "/download/recording/") {
			if r.Method != http.MethodGet || strings.TrimPrefix(r.URL.Path, "/download/recording/") != "download-token-one" {
				t.Error("download without its token")
				w.WriteHeader(401)
				return
			}
			if refuse {
				w.WriteHeader(503)
				return
			}
			downloads++
			w.Header().Set("Content-Type", "video/mp4")
			w.Write(video)
			return
		}
		var req struct {
			Room     string   `json:"room_id"`
			Rooms    []string `json:"room_ids"`
			Record   string   `json:"record_id"`
			Metadata struct {
				Features struct {
					Recording struct {
						Allow bool `json:"is_allow"`
					} `json:"recording_features"`
				} `json:"room_features"`
			} `json:"metadata"`
		}
		raw, _ := io.ReadAll(r.Body)
		if json.Unmarshal(raw, &req) != nil || r.Header.Get("API-KEY") != cfg.Key {
			w.WriteHeader(400)
			return
		}
		switch r.URL.Path {
		case "/auth/room/isRoomActive":
			fmt.Fprintf(w, `{"status":true,"is_active":%t}`, active)
		case "/auth/room/create":
			allowed, active = req.Metadata.Features.Recording.Allow, true
			io.WriteString(w, `{"status":true}`)
		case "/auth/room/getActiveRoomInfo":
			fmt.Fprintf(w, `{"status":true,"room":{"room_info":{"room_id":%q,"sid":"session-one","is_running":1}}}`, req.Room)
		case "/auth/room/getJoinToken":
			io.WriteString(w, `{"status":true,"token":"join"}`)
		case "/auth/room/endRoom":
			active = false
			io.WriteString(w, `{"status":true}`)
		case "/auth/recording/fetch":
			var list []string
			for id, there := range listed {
				if there {
					list = append(list, fmt.Sprintf(`{"record_id":%q,"room_id":%q,"file_size":0.1,"creation_time":"%d"}`, id, req.Rooms[0], time.Now().Unix()))
				}
			}
			if len(list) == 0 {
				io.WriteString(w, `{"status":false,"msg":"no recording found","status_code":"NOT_FOUND"}`)
				return
			}
			fmt.Fprintf(w, `{"status":true,"result":{"recordings_list":[%s]}}`, strings.Join(list, ","))
		case "/auth/recording/getDownloadToken":
			io.WriteString(w, `{"status":true,"token":"download-token-one"}`)
		case "/auth/recording/delete":
			deleted[req.Record]++
			listed[req.Record] = false
			io.WriteString(w, `{"status":true}`)
		default:
			t.Error("unexpected provider endpoint", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(provider.Close)
	cfg.URL = provider.URL
	cfg.RootCAs.AddCert(provider.Certificate())
	var logs bytes.Buffer
	e := newEnv(t, func(c *config.Config) {
		c.Talk.Enabled = true
		c.PlugNmeet = cfg
	})
	e.app.Log = slog.New(slog.NewTextHandler(&logs, nil))
	ctx := t.Context()
	owner := e.user("organiser", false, "user")
	e.user("other", false, "user")
	host, stranger := e.client(), e.client()
	must(t, host.signin("organiser", pw), 200)
	must(t, stranger.signin("other", pw), 200)
	m, err := e.app.Talk.CreatePlugNmeet(ctx, owner.ID, title)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().Add(-time.Minute)
	end := start.Add(time.Hour)
	if err := e.app.Talk.ScheduleMeeting(ctx, owner.ID, m.Token, title, start, &end, nil); err != nil {
		t.Fatal(err)
	}
	meet := "/api/v1/talk/meet/" + m.Token
	q := store.New(e.app.Pool)
	before, _ := q.TalkMeetingByToken(ctx, m.Token)
	later(t, e)

	// Off by default; only the organiser may allow it, and a change moves
	// the meeting to a new provider room.
	if v := must(t, host.do("GET", meet, nil), 200); v.body["recording"] != nil || v.body["recorder"] != true {
		t.Fatal("recording should be off and offered to the organiser", v.body)
	}
	must(t, stranger.do("PUT", meet+"/recording", map[string]bool{"allow": true}), 403)
	if v := must(t, host.do("PUT", meet+"/recording", map[string]bool{"allow": true}), 200); v.body["recording"] != true {
		t.Fatal("recording was not allowed")
	}
	after, _ := q.TalkMeetingByToken(ctx, m.Token)
	// Whoever is still in the old room is put out now, not a minute later.
	soon := func(change string) {
		t.Helper()
		var due bool
		if err := e.app.Pool.QueryRow(ctx, `SELECT run_at <= now() FROM jobs WHERE kind = $1 AND state = 'pending'`, plugnmeet.CleanupKind).Scan(&due); err != nil || !due {
			t.Fatal(change+" left the old room open until the job's minute", err)
		}
		later(t, e)
	}
	soon("allowing recording")
	if !after.PlugnmeetRecording || *after.PlugnmeetRoomID == *before.PlugnmeetRoomID {
		t.Fatal("allowing recording kept the old room")
	}
	if v := must(t, stranger.do("GET", meet, nil), 200); v.body["recording"] != true || v.body["recorder"] != nil {
		t.Fatal("a visitor is not told the meeting may be recorded, or may change it")
	}
	must(t, host.do("POST", meet+"/plugnmeet", nil), 200)
	mu.Lock()
	if !allowed {
		t.Error("the provider room does not allow recording")
	}
	listed["rec-one"] = true
	mu.Unlock()
	// The organiser's settings name no zone: the event's is used, and with
	// neither, UTC. rec-two carries its start in its id, as the provider's do.
	if _, err := e.app.Pool.Exec(ctx, `UPDATE users SET timezone = 'America/New_York' WHERE id = $1`, owner.ID); err != nil {
		t.Fatal(err)
	}
	began := time.Now().Add(-90 * time.Minute)
	two := fmt.Sprintf("session-one-%d", began.UnixMilli())

	// The provider's signed notification names the recording.
	body := []byte(fmt.Sprintf(`{"id":"ev-1","event":"recording_proceeded","room":{"room_id":%q,"sid":"session-one"},"recording_info":{"record_id":"rec-one","file_size":0.1}}`, *after.PlugnmeetRoomID))
	hook := e.client()
	hook.origin = ""
	hook.extra = http.Header{"Hash-Token": {signedHook(t, cfg, body)}}
	must(t, hook.do("POST", plugNmeetPath, body), 204)
	hook.extra = http.Header{"Hash-Token": {signedHook(t, cfg, body)}}
	must(t, hook.do("POST", plugNmeetPath, body), 204) // a repeat changes nothing

	// A refused download waits and is tried again.
	mu.Lock()
	refuse = true
	mu.Unlock()
	if err := e.app.RunMeetingRecordings(ctx); err != nil {
		t.Fatal(err)
	}
	if got := recordedFiles(t, e, files.User{ID: owner.ID, Username: owner.Username}); len(got) != 0 {
		t.Fatal("a refused download left a file", got)
	}
	if _, err := e.app.Pool.Exec(ctx, `UPDATE plugnmeet_recordings SET due_at = now()`); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	refuse = false
	mu.Unlock()
	if err := e.app.RunMeetingRecordings(ctx); err != nil {
		t.Fatal(err)
	}
	u := files.User{ID: owner.ID, Username: owner.Username}
	got := recordedFiles(t, e, u)
	if len(got) != 1 || !strings.HasPrefix(got[0], "Case review ") || !strings.HasSuffix(got[0], ".mp4") {
		t.Fatalf("recordings in Files: %v", got)
	}
	rc, _, err := e.app.Files.Read(ctx, u, "/Recordings/"+got[0], 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	saved, _ := io.ReadAll(rc)
	rc.Close()
	if !bytes.Equal(saved, video) {
		t.Fatal("the saved recording differs from the provider's file")
	}
	list := must(t, host.do("GET", meet+"/recordings", nil), 200)
	if recs, _ := list.body["recordings"].([]any); len(recs) != 1 || recs[0].(map[string]any)["name"] != got[0] {
		t.Fatal("the meeting does not list its recording", list.body)
	}
	must(t, stranger.do("GET", meet+"/recordings", nil), 403)
	var notes int
	if err := e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM notifications WHERE user_id = $1 AND subject LIKE 'Recording saved: %'`, owner.ID).Scan(&notes); err != nil || notes != 1 {
		t.Fatal("the organiser was not told", notes, err)
	}

	// The provider lists one more whose notification never came.
	mu.Lock()
	listed[two] = true
	mu.Unlock()
	if err := e.app.RunMeetingRecordings(ctx); err != nil {
		t.Fatal(err)
	}
	if got := recordedFiles(t, e, u); len(got) != 2 {
		t.Fatalf("the listed recording was not fetched: %v", got)
	}
	ny, _ := time.LoadLocation("America/New_York")
	if name := "Case review " + began.In(ny).Format("2006-01-02 15.04") + ".mp4"; !slices.Contains(recordedFiles(t, e, u), name) {
		t.Errorf("no recording named for its start in the organiser's zone: %s", name)
	}

	// With no room left the organiser is told at the first try, once, and
	// the recording stays on the provider for a later one.
	if err := e.app.Files.SetUserQuota(ctx, audit.Actor{}, owner.ID, 1); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	listed["rec-three"] = true
	mu.Unlock()
	for range 2 {
		if err := e.app.RunMeetingRecordings(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := e.app.Pool.Exec(ctx, `UPDATE plugnmeet_recordings SET due_at = now() WHERE due_at IS NOT NULL`); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.app.Pool.QueryRow(ctx, `SELECT count(*) FROM notifications WHERE user_id = $1 AND subject LIKE 'Not enough storage to save the recording of Case review.%'`, owner.ID).Scan(&notes); err != nil || notes != 1 {
		t.Fatal("a full quota was said", notes, "times", err)
	}
	if err := e.app.Files.SetUserQuota(ctx, audit.Actor{}, owner.ID, -1); err != nil {
		t.Fatal(err)
	}
	if err := e.app.RunMeetingRecordings(ctx); err != nil {
		t.Fatal(err)
	}
	if got := recordedFiles(t, e, u); len(got) != 3 {
		t.Fatalf("not saved once there was room: %v", got)
	}

	later(t, e)
	must(t, host.do("POST", meet+"/end", nil), 204)
	soon("ending the meeting")
	mu.Lock()
	defer mu.Unlock()
	if deleted["rec-one"] != 1 || deleted[two] != 1 || deleted["rec-three"] != 1 || downloads != 5 {
		t.Fatalf("deleted %v after %d downloads", deleted, downloads)
	}
	for _, secret := range []string{"download-token-one", cfg.Secret} {
		if strings.Contains(logs.String(), secret) {
			t.Fatal("a provider secret reached the log")
		}
	}
}

// later puts the provider clean-up job at its next minute, as the runner
// leaves it between runs.
func later(t *testing.T, e *env) {
	t.Helper()
	if _, err := e.app.Pool.Exec(t.Context(), `INSERT INTO jobs (kind, key, run_at, max_attempts) VALUES ($1, 'recurring', now() + interval '1 minute', 1)
		ON CONFLICT (kind, key) WHERE state IN ('pending', 'running') AND key IS NOT NULL DO UPDATE SET run_at = excluded.run_at`, plugnmeet.CleanupKind); err != nil {
		t.Fatal(err)
	}
}

// recordedFiles names the files in the organiser's Recordings folder.
func recordedFiles(t *testing.T, e *env, u files.User) []string {
	t.Helper()
	_, list, err := e.app.Files.List(t.Context(), u, "/Recordings")
	if errors.Is(err, files.ErrNotFound) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, n := range list {
		names = append(names, n.Name)
	}
	return names
}

// signedHook signs a notification body as the provider does.
func signedHook(t *testing.T, cfg config.PlugNmeet, body []byte) string {
	t.Helper()
	sum := sha256.Sum256(body)
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"iss": cfg.Key, "exp": time.Now().Add(time.Minute).Unix(), "iat": time.Now().Unix(),
		"sha256": base64.StdEncoding.EncodeToString(sum[:]),
	})
	signed, err := token.SignedString([]byte(cfg.Secret))
	if err != nil {
		t.Fatal(err)
	}
	return signed
}
