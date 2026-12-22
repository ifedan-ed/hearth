package nativeapp

import (
	"net/url"
	"strings"
)

// The apps that sign in on the server's web page (internal/auth
// appsignin.go), by the names they give themselves there.
const (
	ClientHearth = "hearth"
	ClientTalk   = "talk"
)

// signinApp is what the page and the way back need of an app.
type signinApp struct {
	name string
	// scheme is the app's own URL scheme, on both systems; pkg its
	// package on Android.
	scheme, pkg string
}

var signinApps = map[string]signinApp{
	ClientHearth: {name: "Hearth", scheme: "hearth", pkg: BundleID},
	ClientTalk:   {name: "Hearth Talk", scheme: "hearthtalk", pkg: TalkBundleID},
}

// systemNames are the platforms as a person knows them.
var systemNames = map[string]string{IOS: "iPhone", IPadOS: "iPad", MacOS: "Mac", Android: "Android"}

// AppName is an app's name on the page ("" for an unknown one).
func AppName(client string) string { return signinApps[client].name }

// SystemName is a platform's name on the page ("" for an unknown one).
func SystemName(platform string) string { return systemNames[platform] }

// SigninReturn is the registered way back to an app after its sign-in on
// the web page: a function from the answer to the address the browser goes
// to, false for an app or platform that is none of ours. An app names only
// itself, never an address, so these are the only places a code can go.
//
//   - iPhone, iPad and Mac: the app's own scheme. The system's sheet
//     (ASWebAuthenticationSession) hands it to the app that opened the
//     sheet and to no other, whoever else claims the scheme.
//   - Android: an intent address, which Chrome and the browsers like it
//     deliver to the named package alone. A scheme by itself could be
//     claimed by any app, and an https App Link does not leave a browser
//     that is already on that site.
func SigninReturn(client, platform string) (back func(url.Values) string, ok bool) {
	app, known := signinApps[client]
	if _, system := systemNames[platform]; !known || !system {
		return nil, false
	}
	return func(answer url.Values) string {
		if platform == Android {
			return "intent://signin?" + answer.Encode() + "#Intent;scheme=" + app.scheme + ";package=" + app.pkg + ";end"
		}
		return app.scheme + "://signin?" + answer.Encode()
	}, true
}

// ReturnFits says whether a browser may be sent back to an app on platform.
// The app that asks says which platform it is on, and anybody can say
// anything: an app on Android that said "ios" would have the code sent to a
// scheme it claimed itself. So an Apple app's address, which names no
// package, goes only to a browser on an Apple system, and Android's, which
// only the named package receives, to any other.
//
// userAgent is the browser's; an iPad calls itself Macintosh, and Chrome and
// Firefox on an iPhone say iPhone as Safari does. A browser on Android asked
// for desktop pages says neither Android nor Apple, and is Android's here.
// uaPlatform is Chromium's Sec-CH-UA-Platform. Safari, Firefox and every
// browser on an iPhone send none; Chromium on a Mac says "macOS"; one on
// Android says "Android", or "Linux" when asked for desktop pages. So
// anything but none and Apple's own names speaks against an Apple system,
// whatever userAgent claims.
func ReturnFits(platform, userAgent, uaPlatform string) bool {
	apple := !strings.Contains(userAgent, "Android") &&
		(strings.Contains(userAgent, "iPhone") || strings.Contains(userAgent, "iPad") ||
			strings.Contains(userAgent, "iPod") || strings.Contains(userAgent, "Macintosh"))
	switch strings.Trim(uaPlatform, `"`) {
	case "", "macOS", "iOS":
	default:
		apple = false
	}
	return apple == (platform != Android)
}
