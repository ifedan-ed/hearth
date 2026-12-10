// Package davns holds the XML namespaces of the desktop and phone sync
// apps' WebDAV properties (oc:fileid, oc:permissions, nc:mount-type,
// nc:is-encrypted, ...). The apps send and expect these exact URIs, so
// they are wire values that never change; they are written here once and
// every package that reads or writes the properties (webdav, caldav) and
// their tests take them from here.
package davns

const (
	// OC is the namespace of the sync apps' older properties (prefix oc).
	OC = "http://owncloud.org/ns"
	// NC is the namespace of their newer properties (prefix nc).
	NC = "http://nextcloud.org/ns"
)
