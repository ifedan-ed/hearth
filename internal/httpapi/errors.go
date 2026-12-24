package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/fault"
	"hearth/internal/lookback"
	"hearth/internal/netguard"
)

// apiError is every error response's body: a stable code the web app acts
// on (confirm_required opens the password prompt, throttled shows the wait),
// a short message for people, and for invalid input the fields at fault.
type apiError struct {
	Status  int          `json:"status"`
	Code    string       `json:"code"`
	Message string       `json:"message"`
	Errors  []fieldError `json:"errors,omitempty"`
	// Details are machine-readable facts whose shape is fixed per code
	// (the sync API's section 14); absent elsewhere.
	Details any `json:"details,omitempty"`
	headers http.Header
}

type fieldError struct {
	Location string `json:"location,omitempty"`
	Message  string `json:"message"`
}

func (e *apiError) Error() string             { return e.Message }
func (e *apiError) GetStatus() int            { return e.Status }
func (e *apiError) GetHeaders() http.Header   { return e.headers }
func (e *apiError) ContentType(string) string { return "application/problem+json" }

func init() {
	// Hearth answers empty lists as [], never null, so the web app's types
	// need no null checks on them.
	huma.DefaultArrayNullable = false
	// Huma's own errors (unparseable input, failed validation, unknown
	// route parts) take the same shape as Hearth's.
	huma.NewError = func(status int, msg string, errs ...error) huma.StatusError {
		e := &apiError{Status: status, Code: codeFor(status), Message: msg}
		for _, err := range errs {
			var d *huma.ErrorDetail
			if errors.As(err, &d) {
				e.Errors = append(e.Errors, fieldError{Location: d.Location, Message: d.Message})
			} else if err != nil {
				e.Errors = append(e.Errors, fieldError{Message: err.Error()})
			}
		}
		return e
	}
}

func codeFor(status int) string {
	switch status {
	case 400:
		return "bad_request"
	case 401:
		return "unauthorized"
	case 403:
		return "forbidden"
	case 404:
		return "not_found"
	case 409:
		return "conflict"
	case 413:
		return "too_large"
	case 422:
		return "invalid"
	case 429:
		return "throttled"
	}
	return "error"
}

// toAPI turns what a handler or service returned into the response: a
// fault as it says, anything else logged (and so reported) as a 500 that
// tells the caller nothing about the inside.
func toAPI(ctx context.Context, log *slog.Logger, err error) error {
	var already *apiError
	if errors.As(err, &already) {
		return already
	}
	if f, ok := fault.As(err); ok {
		e := &apiError{Status: f.Status, Code: f.Code, Message: f.Message, Details: f.Details}
		if f.RetryAfter > 0 {
			e.headers = http.Header{"Retry-After": {strconv.Itoa(int(f.RetryAfter.Seconds() + 0.999))}}
		}
		return e
	}
	if lookback.Refused(err) || errors.Is(err, netguard.ErrClosed) {
		// A copy for looking back refused below the handler: the database
		// or the way out (docs/look-back.md).
		f := lookback.ErrRefused
		return &apiError{Status: f.Status, Code: f.Code, Message: f.Message}
	}
	if errors.Is(err, context.Canceled) {
		return &apiError{Status: 499, Code: "canceled", Message: "Canceled"}
	}
	log.ErrorContext(ctx, "request failed", "err", err)
	return &apiError{Status: 500, Code: "error", Message: "Something went wrong"}
}

// writeErr answers from a middleware, before any handler.
func (s *Server) writeErr(ctx huma.Context, err error) {
	if a, ok := ctx.Operation().Metadata["access"].(Access); ok && a.deniedLocation != "" && ctx.Header("Authorization") == "" {
		ctx.SetHeader("Location", a.deniedLocation)
		ctx.SetHeader("Cache-Control", "no-store")
		ctx.SetHeader("Referrer-Policy", "no-referrer")
		ctx.SetStatus(http.StatusSeeOther)
		return
	}
	e := toAPI(ctx.Context(), s.log, err).(*apiError)
	for k, v := range e.headers {
		for _, x := range v {
			ctx.AppendHeader(k, x)
		}
	}
	ctx.SetHeader("Content-Type", "application/problem+json")
	ctx.SetStatus(e.Status)
	_ = json.NewEncoder(ctx.BodyWriter()).Encode(e)
}
