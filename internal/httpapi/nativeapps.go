package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/appreports"
	"hearth/internal/auth"
	"hearth/internal/auth/session"
	"hearth/internal/fault"
	"hearth/internal/nativeapp"
)

// What the native apps (internal/nativeapp) need from the server beside
// the API they share with the web: the association files their systems
// fetch, the web view's one-time ticket, the API version and oldest
// build served, and the problem reports the apps send.

// MountNativeApps serves the association files at the addresses Apple's
// and Google's systems fetch (more specific than the web app's
// catch-all, so neither is ever answered with its page). Both are built
// once: they change only with a new release.
func (s *Server) MountNativeApps(mux Mux) {
	serve := func(body []byte) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			h := w.Header()
			h.Set("Content-Type", "application/json")
			// Apple's and Google's fetchers keep their own copies for
			// days; an hour here is for everyone else on the way.
			h.Set("Cache-Control", "public, max-age=3600")
			h.Set("Content-Length", strconv.Itoa(len(body)))
			_, _ = w.Write(body)
		}
	}
	mux.HandleFunc("GET /.well-known/apple-app-site-association", serve(nativeapp.AppleAppSiteAssociation()))
	mux.HandleFunc("GET /.well-known/assetlinks.json", serve(nativeapp.AssetLinks()))
	// iOS's installer's addresses for ad hoc builds (appreleases.go).
	s.mountAppInstall(mux)
}

// errUpdateRequired answers a native app older than its platform's
// NATIVE_MIN_BUILD_*: the app shows "Update Hearth" instead of failing
// on an answer it does not understand.
func errUpdateRequired(a nativeapp.App, minBuild int) *fault.Error {
	e := fault.New(http.StatusUpgradeRequired, "app_update_required", "Update Hearth")
	e.Details = map[string]any{"platform": a.Platform, "build": a.Build, "minBuild": minBuild}
	return e
}

// nativeInfoPath is an API address an outdated app may still read: it is
// how the app learns what to tell its person. The releases under it
// (updatePaths) stay open too: they are how it updates.
const nativeInfoPath = Prefix + "/apps/native"

// NativeApps marks every answer under /api/v1 with the API version
// (X-Hearth-API) and refuses a native app's request whose build is below
// its platform's minimum with 426 app_update_required. A request with no
// X-Hearth-App, or one that cannot be read, is never refused for it: the
// Expo app and browsers send none.
func (s *Server) NativeApps(next http.Handler) http.Handler {
	version := strconv.Itoa(nativeapp.APIVersion)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != Prefix && !strings.HasPrefix(r.URL.Path, Prefix+"/") {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set(nativeapp.APIHeader, version)
		a, ok := nativeapp.ParseApp(r.Header.Get(nativeapp.AppHeader))
		if ok && s.cfg.NativeMinBuilds.TooOld(a) &&
			!(r.Method == http.MethodGet && r.URL.Path == nativeInfoPath) && !updatePath(r.URL.Path) {
			e := toAPI(r.Context(), s.log, errUpdateRequired(a, s.cfg.NativeMinBuilds.Min(a.Platform))).(*apiError)
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(e.Status)
			_ = json.NewEncoder(w).Encode(e)
			return
		}
		// The app, for answers shaped to what its build can show
		// (nativeapp.AppOf).
		if ok {
			r = r.WithContext(nativeapp.WithApp(r.Context(), a))
		}
		next.ServeHTTP(w, r)
	})
}

// ticketDoorAccess admits the web view's ticket exchange. The ticket is
// the secret, so no CSRF token is asked (the web view has none yet) and
// no session is needed. What is still refused is a post from another
// site's page (Sec-Fetch-Site cross-site or same-site, or another
// Origin): it could sign a person's browser in to someone else's
// account with that someone's ticket. The app's own post is a
// navigation it starts itself (WKWebView's load of a POST request,
// Android's WebView.postUrl), which browsers send with Sec-Fetch-Site
// none and no Origin or Origin "null".
func (s *Server) ticketDoorAccess(ctx huma.Context, next func(huma.Context)) {
	switch ctx.Header("Sec-Fetch-Site") {
	case "cross-site", "same-site":
		s.writeErr(ctx, errCrossSite)
		return
	}
	if o := ctx.Header("Origin"); o != "" && o != "null" && o != s.cfg.Origin() {
		s.writeErr(ctx, errCrossSite)
		return
	}
	// A web view sends no credentials of its own here: a sync token, an
	// app's Bearer token or an app password at this door is a client
	// that took a wrong turn, refused as anywhere else it does not open.
	if ctx.Header("Authorization") != "" {
		s.writeErr(ctx, errSyncToken)
		return
	}
	// A cookie the web view already has (an earlier exchange's), so the
	// exchange can end it instead of leaving it behind. Only a browser
	// cookie: a Bearer token is no web view's.
	var sess *session.Session
	if c, err := huma.ReadCookie(ctx, s.cookieName); err == nil {
		sess, _ = s.auth.Sessions().GetBrowser(ctx.Context(), c.Value)
	}
	next(huma.WithContext(ctx, context.WithValue(ctx.Context(), sessionKey{}, sess)))
}

// safeNext is where a web view may land after the exchange: a path on
// this site, never another site's address ("//host", "/\host", which
// browsers read as one), nothing with control characters, and short.
// "" when next is none of that.
func safeNext(next string) string {
	if len(next) == 0 || len(next) > 2048 || next[0] != '/' || strings.HasPrefix(next, "//") || strings.ContainsAny(next, "\\") {
		return ""
	}
	for _, r := range next {
		if r < 0x20 || r == 0x7f {
			return ""
		}
	}
	u, err := url.Parse(next)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil || u.Opaque != "" {
		return ""
	}
	return next
}

// signInPage is where a refused exchange lands: the web app's sign-in,
// which every address shows when nobody is signed in.
const signInPage = "/"

type webTicketInput struct {
	Body *struct {
		Next string `json:"next,omitempty" maxLength:"2048" doc:"Where the web view lands after the exchange, a path of this site (default /)"`
	} `required:"false"`
}

type webTicketOutput struct {
	Body struct {
		Ticket    string `json:"ticket" doc:"One use, opaque, base64url"`
		ExpiresIn int    `json:"expiresIn" doc:"Seconds the ticket waits to be exchanged"`
	}
}

type webTicketExchangeInput struct {
	RawBody []byte `contentType:"application/x-www-form-urlencoded"`
}

type webTicketExchangeOutput struct {
	Status       int
	Location     string `header:"Location"`
	SetCookie    string `header:"Set-Cookie"`
	CacheControl string `header:"Cache-Control"`
}

type nativeInfoOutput struct {
	Body struct {
		API      int                 `json:"api" doc:"The API version the apps are built against (also the X-Hearth-API header)"`
		MinBuild nativeapp.MinBuilds `json:"minBuild" doc:"The oldest build served per platform; 0: any. The iPad app is the ios build."`
		// Signup: the sign-in page offers Create account, so an app's
		// sign-in links to it (/?signup opens it).
		Signup bool `json:"signup" doc:"Accounts can be created from the sign-in page (open /?signup in a browser)"`
		// WebSignin: this server signs the apps in on its web page
		// (appsignin.go); a server from before it has no such field.
		WebSignin webSignin `json:"webSignin" doc:"Signing in on this server's web page (POST /auth/app-signin/start)"`
	}
}

var errBadNext = fault.New(422, "invalid", "next must be a path of this site")

// appHandoffInput asks for a code that signs another app in.
type appHandoffInput struct {
	Body struct {
		Client     string `json:"client" enum:"talk" doc:"The app to sign in"`
		DeviceName string `json:"deviceName" maxLength:"100" doc:"The device's name, shown in the person's sessions"`
		Platform   string `json:"platform" enum:"ios,ipados,macos,android"`
	}
}

type appHandoffOutput struct {
	Body struct {
		Code      string `json:"code"`
		ExpiresIn int    `json:"expiresIn" doc:"Seconds the code waits to be exchanged"`
	}
}

type appHandoffExchangeInput struct {
	Body struct {
		Code string `json:"code" maxLength:"64"`
	}
}

func (s *Server) registerNativeApps() {
	tags := []string{"Native apps"}
	register(s, huma.Operation{OperationID: "apps-native", Method: http.MethodGet, Path: "/apps/native", Tags: tags,
		Summary: "The API version and the oldest native app builds served"}, Public,
		func(ctx context.Context, _ *empty) (*nativeInfoOutput, error) {
			out := &nativeInfoOutput{}
			out.Body.API, out.Body.MinBuild = nativeapp.APIVersion, s.cfg.NativeMinBuilds
			out.Body.Signup = s.waysBoot(ctx).Signup
			out.Body.WebSignin = s.webSigninInfo(ctx)
			return out, nil
		})

	register(s, huma.Operation{OperationID: "web-ticket", Method: http.MethodPost, Path: "/auth/web-ticket", Tags: []string{"Sign-in"},
		DefaultStatus: http.StatusCreated, Summary: "A one-time ticket that signs the app's web view in",
		Description: "Only the native app's own session (Bearer, signed in with X-Hearth-Client: app); a browser gets 403 app_only. " +
			"The ticket works once, within expiresIn seconds, at POST /api/v1/auth/web-ticket/exchange."}, AppSession,
		func(ctx context.Context, in *webTicketInput) (*webTicketOutput, error) {
			next := ""
			if in.Body != nil && in.Body.Next != "" {
				if next = safeNext(in.Body.Next); next == "" {
					return nil, errBadNext
				}
			}
			ticket, err := s.auth.WebTicket(ctx, principal(ctx).Session, next)
			if err != nil {
				return nil, err
			}
			out := &webTicketOutput{}
			out.Body.Ticket, out.Body.ExpiresIn = ticket, int(auth.WebTicketTTL.Seconds())
			return out, nil
		})

	register(s, huma.Operation{OperationID: "app-handoff", Method: http.MethodPost, Path: "/auth/app-handoff", Tags: []string{"Sign-in"},
		DefaultStatus: http.StatusCreated, Summary: "A one-time code that signs another Hearth app in on this device",
		Description: "Only the Hearth app's own session (Bearer, X-Hearth-Client: app), never one handed off itself. The code works once, " +
			"within expiresIn seconds, at POST /api/v1/auth/app-handoff/exchange, and makes a session of that app's own, which ends " +
			"when this one ends. Recorded in the audit log."}, AppSession,
		func(ctx context.Context, in *appHandoffInput) (*appHandoffOutput, error) {
			code, err := s.auth.AppHandoff(ctx, principal(ctx).Session, in.Body.Client, in.Body.DeviceName, in.Body.Platform)
			if err != nil {
				return nil, err
			}
			out := &appHandoffOutput{}
			out.Body.Code, out.Body.ExpiresIn = code, int(auth.AppHandoffTTL.Seconds())
			return out, nil
		})

	register(s, huma.Operation{OperationID: "app-handoff-exchange", Method: http.MethodPost, Path: "/auth/app-handoff/exchange", Tags: []string{"Sign-in"},
		Summary: "Another Hearth app signs in with a handoff code",
		Description: "From the app the code was made for (X-Hearth-Client: app; a browser gets 403 app_only). Answers as a sign-in does, " +
			"with a new app session of its own (its token in the body). A code that is unknown, used or expired, or whose session ended, " +
			"answers 401 handoff_refused. Recorded in the audit log."}, Public,
		func(ctx context.Context, in *appHandoffExchangeInput) (*signinOutput, error) {
			res, err := s.auth.ExchangeAppHandoff(ctx, clientOf(ctx), in.Body.Code)
			countSignin("app_handoff", err)
			if err != nil {
				return nil, err
			}
			return s.signedIn(ctx, res)
		})

	register(s, huma.Operation{OperationID: "web-ticket-exchange", Method: http.MethodPost, Path: "/auth/web-ticket/exchange", Tags: []string{"Sign-in"},
		MaxBodyBytes: 4 << 10, DefaultStatus: http.StatusSeeOther, Summary: "The web view's sign-in with a ticket (a form post)",
		Description: "A top-level form post (fields ticket and next) from the app's web view. A good ticket sets the browser session cookie " +
			"and answers 303 to next (a path of this site; otherwise /, also when it is missing). A ticket that is unknown, used or expired " +
			"answers 303 to / (the sign-in page) with no cookie and no detail. No CSRF token; a post from another site is refused (403 cross_site)."},
		WebTicketDoor,
		func(ctx context.Context, in *webTicketExchangeInput) (*webTicketExchangeOutput, error) {
			form, _ := url.ParseQuery(string(in.RawBody))
			res, ticketNext, err := s.auth.ExchangeWebTicket(ctx, clientOf(ctx), form.Get("ticket"))
			countSignin("web_ticket", err)
			out := &webTicketExchangeOutput{Status: http.StatusSeeOther, Location: signInPage, CacheControl: "no-store"}
			if err != nil {
				var f *fault.Error
				if errors.As(err, &f) && f.Status < 500 {
					// Refused or held back: the sign-in page, saying nothing.
					return out, nil
				}
				return nil, err
			}
			// The cookie the web view had from an earlier exchange of the
			// same app ends: one web view session per app at a time.
			if old := cookieSession(ctx); old != nil && old.Parent == res.Session.Parent {
				if err := s.auth.Sessions().Delete(ctx, old); err != nil {
					return nil, err
				}
			}
			c := s.sessionCookie(res.Token)
			out.SetCookie = c.String()
			if n := safeNext(form.Get("next")); n != "" {
				out.Location = n
			} else if n := safeNext(ticketNext); n != "" {
				out.Location = n
			}
			return out, nil
		})
}

// appReportInput is a problem report from a native app.
type appReportInput struct {
	Body struct {
		Platform string `json:"platform" enum:"ios,android,macos" doc:"The app's platform"`
		Version  string `json:"version" minLength:"1" maxLength:"64" doc:"The app's version, as its About shows it"`
		Build    int    `json:"build" minimum:"0" maximum:"2147483647" doc:"The app's build number"`
		Device   string `json:"device" minLength:"1" maxLength:"64" doc:"The device's kind (iPhone, iPad, Mac, a phone's model), never its name"`
		Text     string `json:"text" minLength:"1" doc:"The report: the person's words and the app's error kinds and codes, never file names"`
	}
}

type appReportOutput struct {
	Body struct {
		ID int64 `json:"id" doc:"The stored report's id"`
	}
}

// appReport is one report in the admins' list.
type appReport struct {
	ID          int64     `json:"id"`
	Platform    string    `json:"platform"`
	Version     string    `json:"version"`
	Build       int       `json:"build"`
	Device      string    `json:"device"`
	Text        string    `json:"text"`
	At          time.Time `json:"at" doc:"When it was sent"`
	UserID      int64     `json:"userId"`
	Username    string    `json:"username"`
	DisplayName string    `json:"displayName"`
}

type appReportsOutput struct {
	Body struct {
		Reports []appReport `json:"reports" doc:"Newest first; kept 30 days"`
	}
}

type appReportPath struct {
	ID int64 `path:"id"`
}

// registerAppReports is the native apps' problem reports
// (internal/appreports): the apps send them, admins read and delete them.
func (s *Server) registerAppReports() {
	register(s, huma.Operation{OperationID: "apps-native-report", Method: http.MethodPost, Path: "/apps/native/reports", Tags: []string{"Native apps"},
		DefaultStatus: http.StatusCreated, MaxBodyBytes: appreports.MaxBody, Summary: "Send a problem report from the app",
		Description: "The native app's own session only. The whole request may be at most 64 KiB (413 too_large beyond). " +
			"Admins read reports under Administration, Problem reports; they are deleted after 30 days."}, AppSession,
		func(ctx context.Context, in *appReportInput) (*appReportOutput, error) {
			b := in.Body
			id, err := s.appReports.Add(ctx, principal(ctx).User.ID, appreports.Report{
				Platform: b.Platform, Version: b.Version, Build: b.Build, Device: b.Device, Text: b.Text,
			})
			if err != nil {
				return nil, err
			}
			out := &appReportOutput{}
			out.Body.ID = id
			return out, nil
		})

	tags := []string{"Administration"}
	register(s, huma.Operation{OperationID: "admin-app-reports", Method: http.MethodGet, Path: "/admin/app-reports", Tags: tags,
		Summary: "The native apps' problem reports, newest first"}, Admin,
		func(ctx context.Context, _ *empty) (*appReportsOutput, error) {
			list, err := s.appReports.List(ctx)
			if err != nil {
				return nil, err
			}
			out := &appReportsOutput{}
			out.Body.Reports = make([]appReport, len(list))
			for i, r := range list {
				out.Body.Reports[i] = appReport{ID: r.ID, Platform: r.Report.Platform, Version: r.Report.Version, Build: r.Report.Build,
					Device: r.Report.Device, Text: r.Report.Text, At: r.At, UserID: r.UserID, Username: r.Username, DisplayName: r.DisplayName}
			}
			return out, nil
		})

	register(s, huma.Operation{OperationID: "admin-app-report-delete", Method: http.MethodDelete, Path: "/admin/app-reports/{id}", Tags: tags,
		Summary: "Delete a problem report"}, AdminFresh,
		func(ctx context.Context, in *appReportPath) (*empty, error) {
			return &empty{}, s.appReports.Delete(ctx, in.ID)
		})
}
