package nativeapp

import (
	"context"
	"strconv"
	"strings"
)

// AppHeader is the header each native app sends with every request:
// "<platform>/<build>", e.g. "ios/412". The Expo app and browsers send
// none.
const AppHeader = "X-Hearth-App"

// APIHeader carries APIVersion on every answer under /api/v1.
const APIHeader = "X-Hearth-API"

// Platforms, as the apps name themselves in AppHeader.
const (
	IOS     = "ios"
	IPadOS  = "ipados"
	MacOS   = "macos"
	Android = "android"
)

// MinBuilds are the oldest builds the server still serves, per platform
// (NATIVE_MIN_BUILD_IOS, _MACOS, _ANDROID; 0: no minimum). The iPad app
// is the iPhone app's build, so it shares IOS's minimum.
type MinBuilds struct {
	IOS     int `json:"ios"`
	MacOS   int `json:"macos"`
	Android int `json:"android"`
}

// App is a native app as its header names it.
type App struct {
	Platform string
	Build    int
}

// ParseApp reads AppHeader. Anything that is not exactly a known
// platform, a slash and a positive whole number is not an app's header,
// and ok is false: such requests are served as any other, never refused
// for it.
func ParseApp(v string) (App, bool) {
	platform, build, found := strings.Cut(strings.TrimSpace(v), "/")
	if !found {
		return App{}, false
	}
	switch platform {
	case IOS, IPadOS, MacOS, Android:
	default:
		return App{}, false
	}
	n, err := strconv.Atoi(build)
	// Digits only (Atoi takes a sign) and above zero.
	if err != nil || n <= 0 || build[0] == '+' || build[0] == '-' {
		return App{}, false
	}
	return App{Platform: platform, Build: n}, true
}

// Min is the oldest build this server serves to the app's platform; 0:
// any.
func (m MinBuilds) Min(platform string) int {
	switch platform {
	case IOS, IPadOS:
		return m.IOS
	case MacOS:
		return m.MacOS
	case Android:
		return m.Android
	}
	return 0
}

// TooOld reports whether the app's build is below its platform's
// minimum.
func (m MinBuilds) TooOld(a App) bool { return a.Build < m.Min(a.Platform) }

// AudiobooksFrom is the first build of the native apps whose Library
// opens an audiobook (in Hearth's web reader). Earlier builds know only
// EPUB books and PDFs: Android's opened an audiobook on the PDF screen,
// the iPhone's said "Update Hearth"; the Library leaves audiobooks out
// for them (httpapi reader-library).
const AudiobooksFrom = 29

// OpensAudiobooks reports whether the app's Library opens audiobooks.
func (a App) OpensAudiobooks() bool { return a.Build >= AudiobooksFrom }

type appKey struct{}

// WithApp is ctx for a request a native app sent (httpapi's NativeApps).
func WithApp(ctx context.Context, a App) context.Context {
	return context.WithValue(ctx, appKey{}, a)
}

// AppOf is the native app that sent the request; ok is false for a
// browser, the Expo app and any other caller.
func AppOf(ctx context.Context) (App, bool) {
	a, ok := ctx.Value(appKey{}).(App)
	return a, ok
}
