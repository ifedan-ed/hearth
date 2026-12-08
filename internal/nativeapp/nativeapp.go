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
// team and with the same Android key as Hearth's.
const TalkBundleID = "com.maintainer.hearth.talk"

// AndroidCertSHA256 is the SHA-256 fingerprint of the certificate the
// Android app is signed with (the key kept from the earlier phone app's
// builds), as Android's tools print it.
const AndroidCertSHA256 = "9E:8D:84:CC:19:62:5D:36:FA:14:7E:3F:BD:AE:2B:A4:60:BD:06:53:49:1E:06:26:4E:C1:F4:52:F8:37:8D:EF"

// APIVersion is the version of the API the apps are built against, sent
// as X-Hearth-API with every answer under /api/v1. It goes up only when
// an app built for the old one would break; additions never change it.
const APIVersion = 1

// AppleAppID is the apps' application identifier: team and bundle.
const AppleAppID = AppleTeamID + "." + BundleID

// TalkAppleAppID is Hearth Talk's application identifier.
const TalkAppleAppID = AppleTeamID + "." + TalkBundleID
