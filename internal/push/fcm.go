package push

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/jwt"
)

// FCM sends to Android phones through Firebase Cloud Messaging's HTTP v1
// API, signed in with a Google service account (the OAuth2 JWT grant, as
// Google's own libraries do, without pulling them in).
type FCM struct {
	project  string
	tokens   oauth2.TokenSource
	client   *http.Client
	endpoint string // replaced in tests
}

// serviceAccount is the part of a Google service account's JSON key used.
type serviceAccount struct {
	ProjectID   string `json:"project_id"`
	ClientEmail string `json:"client_email"`
	PrivateKey  string `json:"private_key"`
	TokenURI    string `json:"token_uri"`
}

// NewFCM reads a service account's JSON key.
func NewFCM(serviceAccountJSON string) (*FCM, error) {
	var sa serviceAccount
	if err := json.Unmarshal([]byte(serviceAccountJSON), &sa); err != nil {
		return nil, fmt.Errorf("PUSH_FCM_SERVICE_ACCOUNT_FILE: %w", err)
	}
	if sa.ProjectID == "" || sa.ClientEmail == "" || sa.PrivateKey == "" || sa.TokenURI == "" {
		return nil, errors.New("PUSH_FCM_SERVICE_ACCOUNT_FILE: project_id, client_email, private_key and token_uri are required")
	}
	conf := &jwt.Config{Email: sa.ClientEmail, PrivateKey: []byte(sa.PrivateKey), TokenURL: sa.TokenURI,
		Scopes: []string{"https://www.googleapis.com/auth/firebase.messaging"}}
	client := &http.Client{Timeout: 20 * time.Second}
	ctx := context.WithValue(context.Background(), oauth2.HTTPClient, client)
	return &FCM{project: sa.ProjectID, tokens: oauth2.ReuseTokenSource(nil, conf.TokenSource(ctx)), client: client,
		endpoint: "https://fcm.googleapis.com"}, nil
}

// fcmMessage is FCM v1's message: a notification Android shows by itself
// when the app is asleep, and the data the app reads when tapped. The
// notification's tag names Hearth's notification (fcmTag), so the app
// can take that one off the shade when it is read or removed elsewhere.
type fcmMessage struct {
	Message struct {
		Token        string            `json:"token"`
		Notification map[string]string `json:"notification"`
		Data         map[string]string `json:"data"`
		Android      struct {
			Priority     string `json:"priority"`
			Notification struct {
				Count int64  `json:"notification_count"`
				Tag   string `json:"tag,omitempty"`
			} `json:"notification"`
		} `json:"android"`
	} `json:"message"`
}

// Send delivers m to one Android device. ErrUnregistered means the token
// is dead and must be forgotten.
func (f *FCM) Send(ctx context.Context, device string, m Message) error {
	var msg fcmMessage
	msg.Message.Token = device
	msg.Message.Notification = map[string]string{"title": m.Title, "body": m.Body}
	msg.Message.Data = map[string]string{"id": strconv.FormatInt(m.ID, 10), "kind": m.Kind, "link": m.Link,
		"account": strconv.FormatInt(m.Account, 10)}
	msg.Message.Android.Priority = "high"
	msg.Message.Android.Notification.Count = m.Badge
	msg.Message.Android.Notification.Tag = fcmTag(m.ID)
	body, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	return f.post(ctx, body)
}

// fcmTag is the tag Android shows notification id under ("n7"; none for
// a push that is no stored notification, such as the test push). The
// apps find Hearth's shown notifications by it.
func fcmTag(id int64) string {
	if id == 0 {
		return ""
	}
	return "n" + strconv.FormatInt(id, 10)
}

// post sends one message to FCM's send endpoint.
func (f *FCM) post(ctx context.Context, body []byte) error {
	tok, err := f.tokens.Token()
	if err != nil {
		return fmt.Errorf("fcm sign-in: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.endpoint+"/v1/projects/"+f.project+"/messages:send", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	req.Header.Set("Content-Type", "application/json")
	res, err := f.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusOK {
		_, _ = io.Copy(io.Discard, res.Body)
		return nil
	}
	var e struct {
		Error struct {
			Status  string `json:"status"`
			Details []struct {
				ErrorCode string `json:"errorCode"`
			} `json:"details"`
		} `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(res.Body, 8<<10)).Decode(&e)
	code := ""
	for _, d := range e.Error.Details {
		if d.ErrorCode != "" {
			code = d.ErrorCode
		}
	}
	if code == "UNREGISTERED" || e.Error.Status == "NOT_FOUND" {
		return fmt.Errorf("%w: fcm %d %s", ErrUnregistered, res.StatusCode, code)
	}
	return fmt.Errorf("fcm: %d %s %s", res.StatusCode, e.Error.Status, code)
}
