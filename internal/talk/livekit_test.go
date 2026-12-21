package talk

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLiveKitErrorPrivacy(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"msg":"unavailable number +12025550123 and account private-name"}`))
	}))
	defer srv.Close()
	lk := &LiveKit{APIURL: srv.URL, Key: "test", Secret: "test"}
	_, err := lk.twirp(t.Context(), "RemoveParticipant", "room", nil)
	if err == nil || err.Error() != "livekit: livekit.RoomService/RemoveParticipant: HTTP 400" {
		t.Fatalf("unexpected LiveKit error: %v", err)
	}
}

func TestLiveKitUnknownParticipantList(t *testing.T) {
	for _, tc := range []struct {
		body        string
		unavailable bool
	}{
		{`{"code":"unavailable","msg":"private-name"}`, true},
		{`{"msg":"unrelated not_found"}`, false},
		{`not_found`, false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(tc.body))
		}))
		lk := &LiveKit{APIURL: srv.URL, Key: "test", Secret: "test"}
		_, err := lk.participants(t.Context(), 11)
		srv.Close()
		if err == nil || errors.Is(err, errLiveKitUnavailable) != tc.unavailable {
			t.Fatalf("unexpected classification: %v", err)
		}
	}
}

func TestLiveKitMissingParticipant(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"code":"not_found","msg":"no participant"}`))
	}))
	defer srv.Close()
	lk := &LiveKit{APIURL: srv.URL, Key: "test", Secret: "test"}
	if err := lk.removeParticipant(t.Context(), 11, 42); err != nil {
		t.Fatal(err)
	}
}
