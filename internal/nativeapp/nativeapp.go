// Package nativeapp is what the server knows about Hearth's own native
// apps (iPhone, iPad and Mac in SwiftUI; Android in Compose): who they
// are, so the operating systems trust this server for their passkeys and
// links (association.go), and which builds the server still serves
// (version.go).
//
// The identities below are properties of the product, like the phone
// app's built-in address: every Hearth server is opened by the same apps,
// so they are constants in this one file, never settings. Changing the
// Android signing key or the Apple team means a new value here and a new
// release of the server.
package nativeapp

// AppleTeamID is the Apple developer team that signs the apps.
const AppleTeamID = "BCNM824X74"

// BundleID is the apps' bundle identifier on Apple's platforms (one
// universal app for iPhone, iPad and Mac) and the package name on
// Android.
const BundleID = "com.maintainer.hearth"

// TalkBundleID is Hearth Talk's bundle identifier on Apple's platforms
// and its package name on Android: an app of its own, signed by the same
// team as Hearth's.
const TalkBundleID = "com.maintainer.hearth.talk"

// AndroidCertSHA256 is the SHA-256 fingerprint of the certificate the
// Android apps offered for download are signed with (the key kept from the
// earlier phone app's builds), as Android's tools print it. The same key
// signs what is uploaded to Google Play, but Play signs again what people
// install from it: PlayCertSHA256 and TalkPlayCertSHA256.
const AndroidCertSHA256 = "9E:8D:84:CC:19:62:5D:36:FA:14:7E:3F:BD:AE:2B:A4:60:BD:06:53:49:1E:06:26:4E:C1:F4:52:F8:37:8D:EF"

// PlayCertSHA256 and TalkPlayCertSHA256 are the certificates Google Play
// signs its copies of Hearth and Hearth Talk with (Play App Signing): one
// for each app, made and kept by Google. They are read from the Play
// Developer API (generatedApks) or the Play Console, "App signing", and
// are the same for every version of an app.
const (
	PlayCertSHA256     = "FC:CC:66:4C:0D:A0:83:6A:91:D7:1A:0F:FC:38:F4:01:F9:9A:C8:A5:AD:12:51:C3:9F:66:23:B8:34:2D:35:78"
	TalkPlayCertSHA256 = "9E:E1:D7:66:11:B8:D7:CC:23:B3:42:CF:0D:83:19:33:D7:99:BD:11:E9:73:09:2F:36:4D:13:2B:07:E8:28:B9"
)

// APIVersion is the version of the API the apps are built against, sent
// as X-Hearth-API with every answer under /api/v1. It goes up only when
// an app built for the old one would break; additions never change it.
const APIVersion = 1

// AppleAppID is the apps' application identifier: team and bundle.
const AppleAppID = AppleTeamID + "." + BundleID

// TalkAppleAppID is Hearth Talk's application identifier.
const TalkAppleAppID = AppleTeamID + "." + TalkBundleID
