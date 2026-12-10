package push

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeGoogle is Google's token endpoint and FCM's send endpoint.
func fakeGoogle(t *testing.T, answer func(token string) (int, string)) (*FCM, *[]map[string]any) {
	t.Helper()
	var got []map[string]any
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("grant_type") != "urn:ietf:params:oauth:grant-type:jwt-bearer" || r.Form.Get("assertion") == "" {
			t.Errorf("token request: %v", r.Form)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"ya29.test","token_type":"Bearer","expires_in":3600}`))
	})
	mux.HandleFunc("/v1/projects/proj/messages:send", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ya29.test" {
			t.Errorf("auth: %q", r.Header.Get("Authorization"))
		}
		var body map[string]any
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		got = append(got, body)
		tok := body["message"].(map[string]any)["token"].(string)
		status, out := answer(tok)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(out))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	k, _ := rsa.GenerateKey(rand.Reader, 2048)
	der, _ := x509.MarshalPKCS8PrivateKey(k)
	sa, _ := json.Marshal(map[string]string{"type": "service_account", "project_id": "proj", "client_email": "push@proj.iam.gserviceaccount.com",
		"private_key": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})), "token_uri": srv.URL + "/token"})
	f, err := NewFCM(string(sa))
	if err != nil {
		t.Fatal(err)
	}
	f.endpoint = srv.URL
	return f, &got
}

func TestFCMSends(t *testing.T) {
	f, got := fakeGoogle(t, func(tok string) (int, string) {
		switch tok {
		case "dead":
			return 404, `{"error":{"status":"NOT_FOUND","details":[{"errorCode":"UNREGISTERED"}]}}`
		case "busy":
			return 503, `{"error":{"status":"UNAVAILABLE"}}`
		}
		return 200, `{"name":"projects/proj/messages/1"}`
	})
	m := Message{Title: "Hearth", Body: "Ada shared Plans", ID: 7, Kind: "share", Link: "/files", Badge: 2}
	if err := f.Send(t.Context(), "phone", m); err != nil {
		t.Fatal(err)
	}
	msg := (*got)[0]["message"].(map[string]any)
	if msg["notification"].(map[string]any)["body"] != "Ada shared Plans" || msg["data"].(map[string]any)["id"] != "7" ||
		msg["android"].(map[string]any)["notification"].(map[string]any)["notification_count"] != 2.0 ||
		// The tag by which the app takes it off the shade later.
		msg["android"].(map[string]any)["notification"].(map[string]any)["tag"] != "n7" {
		t.Fatalf("message: %v", msg)
	}
	if err := f.Send(t.Context(), "dead", m); !errors.Is(err, ErrUnregistered) {
		t.Fatal(err)
	}
	if err := f.Send(t.Context(), "busy", m); err == nil || errors.Is(err, ErrUnregistered) {
		t.Fatal(err)
	}
}

func TestFCMNeedsAWholeKey(t *testing.T) {
	if _, err := NewFCM(`{"project_id":"p"}`); err == nil || !strings.Contains(err.Error(), "required") {
		t.Fatal(err)
	}
	if _, err := NewFCM(`not json`); err == nil {
		t.Fatal("accepted text")
	}
}
