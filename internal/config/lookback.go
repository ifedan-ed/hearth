package config

import "slices"

// ForLookBack is these settings for a copy made for looking back
// (docs/look-back.md): only what reading the copy needs is taken over, by
// name. Everything else is left at its zero value, which is "not set up"
// for every outside service. So a setting added later is off in a copy
// until it is put here, and one that makes Hearth send, fetch or call
// anything never is.
func (c *Config) ForLookBack() *Config {
	out := &Config{
		Role: c.Role, Listen: c.Listen, MetricsListen: c.MetricsListen, PublicURL: c.PublicURL, TrustedProxies: c.TrustedProxies,
		DatabaseURL: c.DatabaseURL, DatabaseMaxConns: c.DatabaseMaxConns, ValkeyURL: c.ValkeyURL, MasterKey: c.MasterKey,
		Storage: c.Storage, Files: c.Files, Sessions: c.Sessions, Signin: c.Signin,
		Media: c.Media, Images: c.Images, PDF: c.PDF, Typst: c.Typst, Jobs: c.Jobs, Photos: c.Photos, WebAssets: c.WebAssets,
		ShutdownGrace: c.ShutdownGrace, ScratchDir: c.ScratchDir, LogLevel: c.LogLevel, WebDir: c.WebDir,
	}
	// The apps that were off stay off, and so are the two that are another
	// server's, Mail and Office, and Talk, which opens only on a device it
	// has registered: a copy registers none.
	out.AppsOff = append(slices.Clone(c.AppsOff), "mail", "office", "talk")
	// People's outside storage on this machine is outside too.
	out.Files.LocalRoots = nil
	// No device syncs with a copy, so the restore guard's place (a
	// cluster's API, perhaps) is not asked.
	out.Files.SyncRestoreGuard = RestoreGuardFolder
	// The timestamp authority and the package mirror's source are outside.
	out.PDF.TSA, out.Typst.PackagesURL = "", ""
	return out
}
