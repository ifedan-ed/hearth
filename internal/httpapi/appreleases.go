package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"hearth/internal/appreleases"
	"hearth/internal/fault"
)

// Hearth's own native app builds (internal/appreleases): the
// list for admins, the downloads, iOS's ad hoc installs and the apps'
// in-app updater. Everything is read from APP_RELEASES_DIR, which a
// release script on the host writes; nothing here writes or signs.

// installPrefix is where iOS's installer fetches an ad hoc build: outside
// the API (it sends no cookie, no CSRF token and no X-Hearth headers) and
// outside the web app's addresses. /app-install/{token}/manifest.plist and
// /app-install/{token}/Hearth.ipa. /app-install/{token} alone is the link
// an operator sends (applink.go).
const installPrefix = appreleases.LinkPath

// updatePaths are the API's releases addresses an app below its
// platform's NATIVE_MIN_BUILD_* may still open: they are how it updates
// (NativeApps). The downloads sit beside the releases, not under them:
// Go's ServeMux refuses releases/files/{path...} next to
// releases/{platform}/latest (neither is more specific).
var updatePaths = []string{nativeInfoPath + "/releases/", nativeInfoPath + "/release-files/"}

// updatePath is an address of updatePaths.
func updatePath(p string) bool {
	for _, u := range updatePaths {
		if strings.HasPrefix(p, u) {
			return true
		}
	}
	return false
}

var (
	errNoRelease = fault.New(http.StatusNotFound, "not_found", "No such release")
	// errInstallHTTPS: iOS installs only from https addresses; a Hearth on
	// plain http (a test, a laptop) cannot hand out install links.
	errInstallHTTPS = fault.New(http.StatusConflict, "https_required", "Installs need Hearth on https")
)

// releaseErr turns the store's "none" into 404 and passes anything else
// on (a broken index or signature is a 500 with its cause in the log).
func releaseErr(err error) error {
	if errors.Is(err, appreleases.ErrNone) {
		return errNoRelease
	}
	return err
}

type releasesOutput struct {
	Body struct {
		Releases []appreleases.Release `json:"releases" nullable:"false" doc:"index.json's releases, newest first; empty when there are none"`
	}
}

type releasePlatformInput struct {
	Platform string `path:"platform" enum:"android,ios,windows,macos,linux"`
}

// desktopRelease is a request for a desktop platform's manifest or for a
// file in a desktop platform's folder: what a sync token may read here
// (DeviceOrDesktopSync). It is decided from the path alone, before the
// handler runs; the file must still be one index.json lists.
func desktopRelease(ctx huma.Context) bool {
	if p := ctx.Param("platform"); p != "" {
		return appreleases.Desktop(p)
	}
	return appreleases.DesktopFile(ctx.Param("path"))
}

type releaseLatestOutput struct {
	Body struct {
		Manifest  string `json:"manifest" doc:"Base64 of update-<platform>.json's exact bytes, which the signature covers"`
		Signature string `json:"signature" doc:"Base64 of the Ed25519 signature over those bytes"`
	}
}

type releaseFileInput struct {
	Path  string `path:"path" doc:"A file index.json lists, e.g. android/hearth-1.3.0-9.apk"`
	Range string `header:"Range"`
}

type installLinkInput struct {
	Body *struct {
		// App is required only of new callers: Hearth's own updater, in
		// builds already installed, sends no app and means Hearth.
		App   string `json:"app,omitempty" enum:"hearth,talk" doc:"Which app's build: hearth or talk; none: Hearth's"`
		Build int    `json:"build,omitempty" minimum:"0" doc:"The iOS build to install; 0 or none: the app's latest"`
	} `required:"false"`
}

type installLinkOutput struct {
	Body struct {
		URL       string    `json:"url" doc:"itms-services://?action=download-manifest&url=<https manifest address with a token>"`
		ExpiresAt time.Time `json:"expiresAt" doc:"When the link stops working"`
	}
}

func (s *Server) registerAppReleases() {
	tags := []string{"Native apps"}
	register(s, huma.Operation{OperationID: "native-release-list", Method: http.MethodGet, Path: "/apps/native/releases", Tags: tags,
		Summary: "Hearth's own native app builds"}, Admin,
		func(ctx context.Context, _ *empty) (*releasesOutput, error) {
			list, err := s.releases.Releases()
			if err != nil {
				return nil, err
			}
			out := &releasesOutput{}
			out.Body.Releases = append([]appreleases.Release{}, list...)
			return out, nil
		})

	register(s, huma.Operation{OperationID: "native-release-latest", Method: http.MethodGet, Path: "/apps/native/releases/{platform}/latest", Tags: tags,
		Summary: "The in-app updater's signed manifest for a platform",
		Description: "The manifest is passed on byte for byte; the app checks the signature with its built-in public key. 404 when the platform has none. " +
			"A sync device's token reads the desktop platforms' (windows, macos, linux) and no other."},
		DeviceOrDesktopSync,
		func(ctx context.Context, in *releasePlatformInput) (*releaseLatestOutput, error) {
			m, sig, err := s.releases.Manifest(in.Platform)
			if err != nil {
				return nil, releaseErr(err)
			}
			out := &releaseLatestOutput{}
			out.Body.Manifest, out.Body.Signature = base64.StdEncoding.EncodeToString(m), sig
			return out, nil
		})

	register(s, withBytes("The build", []string{"application/vnd.android.package-archive", "application/octet-stream"}, huma.Operation{OperationID: "native-release-download", Method: http.MethodGet, Path: "/apps/native/release-files/{path...}", Tags: tags,
		Summary: "A native app build (Range supported)",
		Description: "Only a path index.json lists; any other is 404. An .apk is application/vnd.android.package-archive, an .ipa and a desktop build application/octet-stream. " +
			"A sync device's token reads only files under windows/, macos/ and linux/.",
		Responses: map[string]*huma.Response{"200": {Description: "The build's bytes"}, "206": {Description: "A range of them"}}}),
		DeviceOrDesktopSync,
		func(ctx context.Context, in *releaseFileInput) (*huma.StreamResponse, error) {
			r, err := s.releases.Find(in.Path)
			if err != nil {
				return nil, releaseErr(err)
			}
			return s.serveRelease(r)
		})

	register(s, huma.Operation{OperationID: "native-release-install-link", Method: http.MethodPost, Path: "/apps/native/releases/ios/install-link", Tags: tags,
		Summary: "An itms-services link that installs an iOS build",
		Description: "The link's manifest address carries a token good for about 15 minutes and for this one build. iOS's installer then fetches " +
			"GET " + installPrefix + "{token}/manifest.plist and GET " + installPrefix + "{token}/Hearth.ipa, outside the API and with no sign-in. " +
			"404 when there is no such iOS build; 409 https_required on a Hearth not on https."},
		Device,
		func(ctx context.Context, in *installLinkInput) (*installLinkOutput, error) {
			app, build := appreleases.AppHearth, 0
			if in.Body != nil {
				build = in.Body.Build
				if in.Body.App != "" {
					app = in.Body.App
				}
			}
			r, err := s.releases.Build(app, appreleases.IOS, build)
			if err != nil {
				return nil, releaseErr(err)
			}
			if s.cfg.PublicURL == nil || s.cfg.PublicURL.Scheme != "https" || s.installTokens == nil {
				return nil, errInstallHTTPS
			}
			tok, ends, err := s.installTokens.Mint(r, appreleases.TokenTTL)
			if err != nil {
				return nil, err
			}
			link, err := appreleases.InstallLink(s.cfg.Origin() + installPrefix + tok + "/manifest.plist")
			if err != nil {
				return nil, errInstallHTTPS
			}
			out := &installLinkOutput{}
			out.Body.URL, out.Body.ExpiresAt = link, ends
			return out, nil
		})
}

// serveRelease streams a build with http.ServeContent: Content-Length,
// Range and If-Range come from it. The file is opened before the answer
// starts, so a missing build is still a JSON 404.
func (s *Server) serveRelease(r appreleases.Release) (*huma.StreamResponse, error) {
	f, err := s.releases.Open(r)
	if err != nil {
		return nil, releaseErr(err)
	}
	return &huma.StreamResponse{Body: func(hctx huma.Context) {
		defer f.Close()
		req, w := humago.Unwrap(hctx)
		h := w.Header()
		h.Set("Content-Type", appreleases.ContentType(r.File))
		h.Set("Content-Disposition", contentDisposition("attachment", path.Base(r.File)))
		// The bytes of a path never change (a new build is a new file),
		// but who may fetch them does: private, revalidated by date.
		h.Set("Cache-Control", "private, no-cache")
		http.ServeContent(w, req, path.Base(r.File), r.Date, f)
	}}, nil
}

// mountAppInstall serves iOS's installer: the manifest.plist and the IPA
// a token from install-link opens. A bad, expired or tampered token, or
// one whose build is gone from index.json, is a plain 404.
func (s *Server) mountAppInstall(mux Mux) {
	mux.HandleFunc("GET "+installPrefix+"{token}", s.serveAppLink)
	release := func(w http.ResponseWriter, req *http.Request) (appreleases.Release, bool) {
		if s.installTokens == nil {
			http.NotFound(w, req)
			return appreleases.Release{}, false
		}
		sum, _, err := s.installTokens.Check(req.PathValue("token"))
		if err != nil {
			http.NotFound(w, req)
			return appreleases.Release{}, false
		}
		r, err := s.releases.FindHash(sum)
		if err != nil || r.Platform != appreleases.IOS {
			if err != nil && !errors.Is(err, appreleases.ErrNone) {
				s.log.ErrorContext(req.Context(), "app releases: index", "err", err)
			}
			http.NotFound(w, req)
			return appreleases.Release{}, false
		}
		linkHeaders(w.Header())
		if !s.installAllowed(req) {
			http.Error(w, busyLink, http.StatusTooManyRequests)
			return appreleases.Release{}, false
		}
		return r, true
	}
	mux.HandleFunc("GET "+installPrefix+"{token}/manifest.plist", func(w http.ResponseWriter, req *http.Request) {
		r, ok := release(w, req)
		if !ok {
			return
		}
		ipa := s.cfg.Origin() + installPrefix + req.PathValue("token") + "/Hearth.ipa"
		body := appreleases.Plist(r, ipa, appreleases.Title(r.App))
		w.Header().Set("Content-Type", "application/xml")
		http.ServeContent(w, req, "manifest.plist", r.Date, bytes.NewReader(body))
	})
	mux.HandleFunc("GET "+installPrefix+"{token}/Hearth.ipa", func(w http.ResponseWriter, req *http.Request) {
		r, ok := release(w, req)
		if !ok {
			return
		}
		f, err := s.releases.Open(r)
		if err != nil {
			if !errors.Is(err, appreleases.ErrNone) {
				s.log.ErrorContext(req.Context(), "app releases: open", "err", err)
			}
			http.NotFound(w, req)
			return
		}
		defer f.Close()
		w.Header().Set("Content-Type", appreleases.ContentType(r.File))
		http.ServeContent(w, req, "Hearth.ipa", r.Date, f)
	})
}
