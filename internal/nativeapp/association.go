package nativeapp

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
)

// The association files tell Apple's and Google's systems that the apps
// may act for this server: offer its passkeys and saved passwords
// (webcredentials, get_login_creds), and open its links in the app
// instead of the browser (applinks, handle_all_urls). The systems fetch
// them from https://<host>/.well-known/ themselves, with no cookies and
// following no redirect, so they are plain JSON at exactly those paths.

// linkPaths are the web app's addresses the apps open themselves, in
// Apple's component form; Android's intent filters in the apps name the
// same included paths (Android has no exclusions). Opened with the app
// installed they go to it, otherwise to the website. Included: public
// links (/s/<token>), Files, its folders and files and the reader
// (/files/..., the old /reader addresses), Talk's rooms (/talk/r/<id>),
// the calendar (/calendar/<view>/<day>), and the app's own sign-in link
// (/app/signin/code, from a sign-in begun in the app). Mail is not
// among them: the native apps have no Mail, so its links (/mail,
// /mail?open=...) stay in the browser.
//
// Excluded, and named first because Apple reads the components in order
// and the first match decides: the API, WebDAV and the sync apps'
// addresses; admin; Office's editor (the app opens it in a web view);
// the web's sign-in link (/signin/..., from a sign-in begun in a
// browser, which completes there); Connect a device and the sync apps'
// login flow (they finish in the browser the desktop client opened); a
// signer's link and the public pages (/sign/..., /p/...), which are for
// people without an account.
var linkPaths = []map[string]any{
	{"/": "/api/*", "exclude": true, "comment": "the API"},
	{"/": "/dav/*", "exclude": true, "comment": "WebDAV"},
	{"/": "/remote.php/*", "exclude": true, "comment": "WebDAV at the sync apps' address"},
	{"/": "/index.php/*", "exclude": true, "comment": "the sync apps' addresses"},
	{"/": "/admin*", "exclude": true, "comment": "administration"},
	{"/": "/office/*", "exclude": true, "comment": "Office's editor, opened in a web view"},
	{"/": "/signin/*", "exclude": true, "comment": "a sign-in link of a sign-in begun on the web"},
	{"/": "/connect/*", "exclude": true, "comment": "connecting a sync device, in its browser"},
	{"/": "/login/*", "exclude": true, "comment": "the sync apps' login flow, in its browser"},
	{"/": "/sign/*", "exclude": true, "comment": "a signer's link"},
	{"/": "/p/*", "exclude": true, "comment": "public booking, poll and calendar pages"},
	{"/": "/s/*", "comment": "a public link"},
	{"/": "/files", "comment": "Files"},
	{"/": "/files/*", "comment": "a file or folder in Files, and the reader"},
	{"/": "/reader", "comment": "the reader's old address"},
	{"/": "/reader/*", "comment": "the reader's old addresses"},
	{"/": "/talk", "comment": "Talk"},
	{"/": "/talk/*", "comment": "a Talk room"},
	{"/": "/calendar", "comment": "Calendar"},
	{"/": "/calendar/*", "comment": "a day or an event in Calendar"},
	{"/": "/app/signin/*", "comment": "a sign-in link of a sign-in begun in the app"},
}

// talkLinkPaths are the addresses Hearth Talk opens itself: a meeting's
// link (/meet/<token>), joined in the app as on the meeting's page.
// Hearth's app does not claim them (linkPaths has no /meet), so the
// system has one app to offer. Without Talk installed, the page opens. A
// meeting held by another service is at /join/<token> (pim.MeetingPath),
// in no list here: Talk cannot join it, so it opens in the browser.
var talkLinkPaths = []map[string]any{
	{"/": "/meet/*", "comment": "a Talk meeting"},
}

// AppleAppSiteAssociation is /.well-known/apple-app-site-association:
// passkeys and saved passwords for the apps (webcredentials) and the
// links it opens (applinks), in Apple's current form ("details" with
// "appIDs" and "components").
func AppleAppSiteAssociation() []byte {
	doc := map[string]any{
		"applinks": map[string]any{
			"details": []any{
				map[string]any{"appIDs": []string{AppleAppID}, "components": linkPaths},
				map[string]any{"appIDs": []string{TalkAppleAppID}, "components": talkLinkPaths},
			},
		},
		"webcredentials": map[string]any{"apps": []string{AppleAppID, TalkAppleAppID}},
	}
	b, _ := json.Marshal(doc)
	return b
}

// AssetLinks is /.well-known/assetlinks.json: Android's Digital Asset
// Links statements that Hearth's app and Hearth Talk may open this
// server's links (each app's intent filters say which) and use its
// passkeys and passwords. Google Play's certificates are held back until
// its apps refuse another server's passkey prompt (docs/todo.md, "Google
// Play's signing keys").
func AssetLinks() []byte {
	relations := []string{"delegate_permission/common.handle_all_urls", "delegate_permission/common.get_login_creds"}
	statement := func(pkg string) map[string]any {
		return map[string]any{
			"relation": relations,
			"target": map[string]any{
				"namespace": "android_app", "package_name": pkg,
				"sha256_cert_fingerprints": []string{AndroidCertSHA256},
			},
		}
	}
	doc := []any{statement(BundleID), statement(TalkBundleID)}
	b, _ := json.Marshal(doc)
	return b
}

// AndroidOrigins are the origins Android's Credential Manager puts in a
// passkey's client data when an Android app (not a browser) asks:
// "android:apk-key-hash:" and the signing certificate's SHA-256 in
// unpadded base64url, one for each certificate the apps are installed
// under, Google Play's held back as in AssetLinks. The relying party accepts
// them beside the web's own origin (internal/auth).
func AndroidOrigins() []string {
	var out []string
	for _, cert := range []string{AndroidCertSHA256} {
		raw, err := hex.DecodeString(strings.ReplaceAll(cert, ":", ""))
		if err != nil || len(raw) != 32 {
			// A constant above is wrong: a programming error, caught by the
			// package's tests before it ships.
			panic("nativeapp: not a SHA-256 fingerprint: " + cert)
		}
		out = append(out, "android:apk-key-hash:"+base64.RawURLEncoding.EncodeToString(raw))
	}
	return out
}
