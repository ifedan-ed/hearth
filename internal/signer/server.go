package signer

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"golang.org/x/time/rate"

	"hearth/internal/signer/api"
)

// Signings allowed: a sustained rate and a burst. A person sets up a
// device once; the burst covers a household doing it together, and
// anything faster is a caller gone wrong.
const (
	signRate  = rate.Limit(1) // a second
	signBurst = 20
)

// Handler serves the signer's API (internal/signer/api) for Hearth:
// every path but the health check needs the shared secret, signing is
// rate-limited, and request bodies are capped.
func Handler(s *Signer, secret []byte, log *slog.Logger) http.Handler {
	if log == nil {
		log = slog.Default()
	}
	want := sha256.Sum256(secret)
	lim := rate.NewLimiter(signRate, signBurst)
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+api.PathHealth, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "ok\n")
	})
	mux.HandleFunc("GET "+api.PathStatus, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, s.Status())
	})
	mux.HandleFunc("PUT "+api.PathMode, func(w http.ResponseWriter, r *http.Request) {
		var in api.ModeRequest
		if !readJSON(w, r, 1<<10, &in) {
			return
		}
		if err := s.SetMode(in.Mode); err != nil {
			fail(w, http.StatusBadRequest, api.CodeInvalid, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, s.Status())
	})
	mux.HandleFunc("PUT "+api.PathUploaded, func(w http.ResponseWriter, r *http.Request) {
		var in api.UploadRequest
		// base64 makes the file a third larger, plus the password.
		if !readJSON(w, r, api.MaxUpload*4/3+(4<<10), &in) {
			return
		}
		if err := s.Upload(in.File, in.Password); err != nil {
			var bad errUpload
			if errors.As(err, &bad) {
				fail(w, http.StatusBadRequest, api.CodeInvalid, bad.Error())
				return
			}
			log.Error("upload", "err", err)
			fail(w, http.StatusInternalServerError, api.CodeInternal, "the certificate could not be kept")
			return
		}
		writeJSON(w, http.StatusOK, s.Status())
	})
	mux.HandleFunc("DELETE "+api.PathUploaded, func(w http.ResponseWriter, _ *http.Request) {
		if err := s.RemoveUploaded(); err != nil {
			log.Error("remove uploaded", "err", err)
			fail(w, http.StatusInternalServerError, api.CodeInternal, "the certificate could not be removed")
			return
		}
		writeJSON(w, http.StatusOK, s.Status())
	})
	mux.HandleFunc("POST "+api.PathSign, func(w http.ResponseWriter, r *http.Request) {
		if !lim.Allow() {
			log.Warn("signing refused", "reason", "rate limit")
			fail(w, http.StatusTooManyRequests, api.CodeBusy, "too many signings; try again shortly")
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, api.MaxProfile+1))
		if err != nil || len(body) > api.MaxProfile {
			log.Warn("signing refused", "reason", "larger than the limit")
			fail(w, http.StatusUnprocessableEntity, api.CodeRefused, "the profile is larger than the limit")
			return
		}
		out, err := s.Sign(body)
		var refusal *Refusal
		switch {
		case errors.As(err, &refusal):
			fail(w, http.StatusUnprocessableEntity, api.CodeRefused, refusal.Reason)
		case errors.Is(err, ErrUnsigned):
			fail(w, http.StatusConflict, api.CodeUnsigned, "no usable certificate in this mode")
		case err != nil:
			log.Error("sign", "err", err)
			fail(w, http.StatusInternalServerError, api.CodeInternal, "the profile could not be signed")
		default:
			w.Header().Set("Content-Type", api.MediaSigned)
			w.Header().Set("Cache-Control", "no-store")
			_, _ = w.Write(out)
		}
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != api.PathHealth {
			got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			sum := sha256.Sum256([]byte(got))
			// Hashes of equal length, compared in constant time.
			if !ok || subtle.ConstantTimeCompare(sum[:], want[:]) != 1 {
				log.Warn("request refused", "reason", "wrong or missing secret", "path", r.URL.Path)
				fail(w, http.StatusUnauthorized, api.CodeUnauthorized, "wrong or missing secret")
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

// readJSON decodes a body of at most limit bytes, unknown fields refused.
func readJSON(w http.ResponseWriter, r *http.Request, limit int64, v any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		fail(w, http.StatusBadRequest, api.CodeInvalid, "the request body cannot be read")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, api.Error{Code: code, Message: msg})
}
