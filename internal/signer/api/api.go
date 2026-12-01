// Package api is the wire contract between Hearth and its profile signer
// (cmd/hearth-signer, internal/signer): the paths, the JSON bodies and the
// error codes. Both sides import it, so they cannot drift apart, and it
// imports nothing but the standard library, so Hearth gets none of the
// signer's code with it.
//
// Every path but PathHealth needs "Authorization: Bearer <shared secret>".
package api

import "time"

// The signer's paths.
const (
	// PathHealth answers 200 with no secret (the container's health check).
	PathHealth = "/healthz"
	// PathStatus (GET) answers a Status.
	PathStatus = "/v1/status"
	// PathMode (PUT, a ModeRequest) chooses the certificate and answers a Status.
	PathMode = "/v1/mode"
	// PathUploaded (PUT, an UploadRequest) keeps an uploaded certificate and
	// key; DELETE forgets them. Both answer a Status.
	PathUploaded = "/v1/uploaded"
	// PathSign (POST, the profile's bytes) answers the signed profile
	// (MediaSigned) or an Error.
	PathSign = "/v1/sign"
)

// MediaProfile is what a profile is sent as, and what Hearth serves a
// signed or unsigned one as: Safari offers to install this type.
const MediaProfile = "application/x-apple-aspen-config"

// MediaSigned is the signer's answer to Sign: CMS signed-data (DER) with
// the profile inside.
const MediaSigned = "application/pkcs7-mime"

// MaxProfile is the largest profile the signer reads. Hearth's are about
// 3 KB; a cap keeps a confused caller from making the signer hash
// anything large.
const MaxProfile = 64 << 10

// MaxUpload is the largest certificate upload (a PKCS #12 file or PEM
// with its chain).
const MaxUpload = 256 << 10

// ModeName is which certificate signs.
type ModeName string

const (
	// ModeDomain signs with the server's own TLS certificate for its
	// domain (the default).
	ModeDomain ModeName = "domain"
	// ModeUploaded signs with the certificate an admin uploaded.
	ModeUploaded ModeName = "uploaded"
	// ModeOff signs nothing: profiles go out unsigned.
	ModeOff ModeName = "off"
)

// Valid says whether m is one of the three modes.
func (m ModeName) Valid() bool { return m == ModeDomain || m == ModeUploaded || m == ModeOff }

// Status is what the signer has and which certificate it would sign with.
type Status struct {
	// Mode is the admin's choice.
	Mode ModeName `json:"mode"`
	// Active is the certificate the next profile is signed with: "domain",
	// "uploaded" or "" (profiles go out unsigned: mode off, or the chosen
	// certificate is not usable).
	Active ModeName `json:"active"`
	// Domain is the server's own certificate.
	Domain Certificate `json:"domain"`
	// Uploaded is the uploaded certificate.
	Uploaded Certificate `json:"uploaded"`
}

// Certificate describes one of the two certificates.
type Certificate struct {
	// Present: the signer has one (configured, or uploaded).
	Present bool `json:"present"`
	// Usable: it signs. The domain's must also be trusted by the system's
	// roots and name the domain; an uploaded one must match its key and
	// be within its dates.
	Usable bool `json:"usable"`
	// Problem says why a present certificate is not usable, or why the
	// domain's could not be read ("" when usable or absent).
	Problem string `json:"problem,omitempty"`
	// Subject and Issuer are the certificate's common names (or the full
	// names when they have none).
	Subject string `json:"subject,omitempty"`
	Issuer  string `json:"issuer,omitempty"`
	// NotAfter is when it expires.
	NotAfter *time.Time `json:"notAfter,omitempty"`
	// Trusted: its chain reaches a root the system trusts (an Apple
	// distribution certificate does not: Apple's roots are on Apple's
	// devices, not in the public list).
	Trusted bool `json:"trusted"`
}

// ModeRequest is Mode's body.
type ModeRequest struct {
	Mode ModeName `json:"mode"`
}

// UploadRequest is Uploaded's body: a PKCS #12 file (.p12, .pfx) with its
// password, or PEM text holding the certificate, its chain and its key.
type UploadRequest struct {
	// File is the file's bytes (base64 in JSON).
	File []byte `json:"file"`
	// Password opens a PKCS #12 file; unused for PEM.
	Password string `json:"password,omitempty"`
}

// Error is the body of every refusal.
type Error struct {
	// Code is one of the Code* names.
	Code string `json:"code"`
	// Message says what was wrong, for the admin or the log; it never
	// carries the profile's contents.
	Message string `json:"message"`
}

// Error codes.
const (
	// CodeUnsigned (409 on Sign): nothing signs now (mode off, or the chosen
	// certificate is missing or unusable). Hearth serves the profile
	// unsigned.
	CodeUnsigned = "unsigned"
	// CodeRefused (422 on Sign): the profile is not one the signer signs.
	CodeRefused = "refused"
	// CodeInvalid (400): a malformed request, a bad certificate upload or
	// a mode that cannot be chosen.
	CodeInvalid = "invalid"
	// CodeUnauthorized (401): no secret or the wrong one.
	CodeUnauthorized = "unauthorized"
	// CodeBusy (429): too many signings; try again shortly.
	CodeBusy = "busy"
	// CodeInternal (500): the signer's own fault (a state file it cannot
	// write, say).
	CodeInternal = "internal"
)
