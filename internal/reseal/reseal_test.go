package reseal_test

import (
	"bytes"
	"context"
	"strconv"
	"testing"

	"hearth/internal/atrest"
	"hearth/internal/reseal"
	"hearth/internal/secretbox"
	"hearth/internal/testenv"
)

const (
	isHash     = "a hash or digest, nothing to open"
	isContent  = "plain content (pictures, documents, notes, mail bodies), not sealed"
	isPublic   = "public: an id, a certificate or a public key"
	isEndToEnd = "end to end: sealed on people's devices with keys the server never holds"
	isRetired  = "retired: nothing reads it any more; its table is dropped in a later release (docs/todo.md)"
)

// notSealed is every binary column that holds no value sealed with the
// master key, with why. A new bytea column must be added here or declared
// as a secretbox.Column by the package that seals it: otherwise a master
// key change would leave it unreadable (the bug this package fixed).
var notSealed = map[string]string{
	"app_password_holds.held_hash":      isHash, // a random stand-in hash, put in the row while held
	"app_password_holds.token_hash":     isHash, // the real hash, put back on release
	"app_passwords.token_hash":          isHash,
	"password_resets.token_hash":        isHash,   // a reset link's token, hashed
	"push_devices.phone_key":            isHash,   // the key an app keeps on its phone
	"signups.browser_hash":              isHash,   // the sign-up's browser binding, hashed
	"signups.token_hash":                isHash,   // a confirmation link's token, hashed
	"signups.webauthn_handle":           isPublic, // the account-to-be's WebAuthn user handle (users.webauthn_handle); looked up by value, so never sealed
	"appt_bookings.token_hash":          isHash,
	"appt_poll_votes.token_hash":        isHash,
	"audit_anchors.hash":                isHash,
	"audit_log.hash":                    isHash,
	"audit_log.prev_hash":               isHash,
	"backup_codes.code_hash":            isHash,
	"copilot_pictures.data":             isContent,
	"copilot_pictures.data_dark":        isContent,
	"copilot_presentation_art.data":     isContent,
	"copilot_presentation_art.preview":  isContent,
	"copilot_presentation_art.svg":      isContent,
	"copilot_presentations.file":        isContent,
	"crypt_identities.pass_wrap":        isEndToEnd,
	"crypt_identities.public_bundle":    isPublic,
	"crypt_identities.recovery_wrap":    isEndToEnd,
	"crypt_identities.sealed_private":   isEndToEnd,
	"crypt_keys.id":                     isPublic,
	"crypt_metadata.envelope":           isEndToEnd,
	"crypt_metadata.signer_public":      isPublic,
	"e2ee_links.keep":                   isEndToEnd,
	"e2ee_links.manifest":               isEndToEnd,
	"e2ee_links.salt":                   isPublic,
	"e2ee_links.verifier":               isHash,
	"file_scans.sha256":                 isHash,
	"file_versions.content_hash":        isHash,
	"fs_entries.content_hash":           isHash,
	"index_docs.hash":                   isHash,
	"index_ocr_pages.hash":              isHash,
	"index_parts.hash":                  isHash,
	"index_texts.hash":                  isHash,
	"interview_applicants.token_hash":   isHash, // an applicant's link to choose their date
	"interview_people.token_hash":       isHash, // an applicant's or interviewer's link, looked up by it
	"invites.token_hash":                isHash,
	"mail_blobs.data":                   isContent,
	"mail_signature_pictures.data":      isContent,
	"note_pages.ystate":                 isContent,
	"note_updates.data":                 isContent,
	"passkeys.credential_id":            isPublic,
	"pdf_detections.content_hash":       isHash,
	"photo_assets.first_sha256":         isHash,
	"photo_assets.sha1":                 isHash,
	"photo_assets.sha256":               isHash,
	"photo_assets.thumbhash":            isContent,
	"photo_import_sources.key_sealed":   isRetired, // the Immich import's nightly keys: nothing reads them; the table goes in a later release
	"photo_spines.data":                 isContent,
	"saml_sp_keys.cert":                 isPublic,
	"scan_findings.sha256":              isHash,
	"scan_verdicts.sha256":              isHash,
	"scim_settings.token_hash":          isHash,
	"sign_codes.code_hash":              isHash,
	"sign_requests.doc":                 isContent,
	"sign_requests.record":              isContent,
	"sign_signers.browser_hash":         isHash,
	"sign_signers.token_hash":           isHash,
	"signature_marks.png":               isContent,
	"signing_ca.cert_der":               isPublic,
	"signing_certs.cert_der":            isPublic,
	"space_approved_files.content_hash": isHash, // approved copy of fs_entries.content_hash
	"sync_device_tokens.token_hash":     isHash,
	"sync_manifest_chunks.chunk_hash":   isHash,
	"sync_manifest_chunks.content_hash": isHash,
	"sync_manifests.content_hash":       isHash,
	"sync_manifests.hashes":             isHash,
	"sync_manifests.sizes":              isContent,
	"sync_upload_chunks.hash":           isHash,
	"sync_upload_plans.hashes":          isHash,
	"sync_upload_plans.sizes":           isContent,
	"sync_uploads.hash":                 isHash,
	"sync_uploads.if_hash":              isHash,
	"sync_uploads.joined_hash":          isHash,
	"talk_attachments.data":             isEndToEnd,
	"talk_bots.token_hash":              isHash,
	"talk_generations.commitment":       isPublic,
	"talk_guests.token_hash":            isHash,
	"talk_generations.signature":        isPublic,
	"talk_identities.public_bundle":     isPublic,
	"talk_identities.sealed_identity":   isEndToEnd,
	"talk_messages.body":                isEndToEnd,
	"talk_messages.client_id":           isPublic,
	"talk_room_keys.wrap":               isEndToEnd,
	"talk_room_pictures.data":           isContent,
	"talk_scheduled.body":               isEndToEnd,
	"talk_scheduled.client_id":          isPublic,
	"talk_set_stickers.data":            isContent, // a sticker of a pack from Telegram, converted to WebP
	"talk_set_stickers.thumb":           isContent, // its small still
	"talk_stickers.data":                isContent,
	"talk_unlock_wraps.wrap":            isEndToEnd,
	"theming_images.data":               isContent,
	"typst_bibliographies.written":      isContent,
	"typst_packages.sha256":             isHash,
	"users.webauthn_handle":             isPublic,
}

// TestEveryBinaryColumnIsClassified holds the registry to the schema.
func TestEveryBinaryColumnIsClassified(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx := context.Background()
	sealed := map[string]bool{}
	for _, c := range reseal.Columns() {
		key := c.Table + "." + c.Column
		if sealed[key] {
			t.Errorf("%s is listed twice", key)
		}
		sealed[key] = true
		if notSealed[key] != "" {
			t.Errorf("%s is both sealed and not", key)
		}
	}
	rows, err := pool.Query(ctx, `SELECT table_name || '.' || column_name FROM information_schema.columns
		WHERE table_schema = 'public' AND data_type = 'bytea' ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	seen := map[string]bool{}
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			t.Fatal(err)
		}
		seen[key] = true
		if !sealed[key] && notSealed[key] == "" {
			t.Errorf("%s: declare it as a secretbox.Column where it is sealed, or add it to notSealed with why", key)
		}
	}
	for key := range sealed {
		if !seen[key] {
			t.Errorf("%s is listed but is not a binary column of the schema", key)
		}
	}
	for key := range notSealed {
		if !seen[key] {
			t.Errorf("notSealed names %s, which is not a binary column of the schema", key)
		}
	}
}

// TestRunMovesEverySealedValue seals values the way their packages do
// under one key, changes the key, and reads them back under the new one:
// a two-factor secret (the reported loss), an Office secret (a derived
// key) and an at-rest owner key made by the keyring itself.
func TestRunMovesEverySealedValue(t *testing.T) {
	pool := testenv.Postgres(t)
	ctx := context.Background()
	m1, m2 := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)
	cols := map[string]secretbox.Column{}
	for _, c := range reseal.Columns() {
		cols[c.Table+"."+c.Column] = c
	}
	var uid int64
	if err := pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, webauthn_handle)
		VALUES ('ada', 'x', sha256('ada')) RETURNING id`).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	id := []string{strconv.FormatInt(uid, 10)}
	seal := func(key string, plain string) []byte {
		t.Helper()
		c := cols[key]
		box, err := c.Box(m1)
		if err != nil {
			t.Fatal(err)
		}
		bind, err := c.Context(id)
		if err != nil {
			t.Fatal(err)
		}
		out, err := box.Seal([]byte(plain), bind)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET totp_secret_enc = $2, totp_pending_enc = $3, totp_enabled_at = now() WHERE id = $1`,
		uid, seal("users.totp_secret_enc", "totp"), seal("users.totp_pending_enc", "pending")); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO user_office (user_id, zotero_key) VALUES ($1, $2)`,
		uid, seal("user_office.zotero_key", "zotero")); err != nil {
		t.Fatal(err)
	}
	k1, _ := atrest.NewKeyring(pool, m1)
	keyID, fileKey, err := k1.Current(ctx, "home:9")
	if err != nil {
		t.Fatal(err)
	}

	counts, err := reseal.Run(ctx, pool, reseal.Columns(), m1, m2)
	if err != nil {
		t.Fatal(err)
	}
	moved := map[string]int{}
	for _, c := range counts {
		moved[c.Table+"."+c.Column] = c.Moved
		if c.Lost != 0 {
			t.Errorf("%s.%s: %d lost", c.Table, c.Column, c.Lost)
		}
	}
	for _, key := range []string{"users.totp_secret_enc", "users.totp_pending_enc", "user_office.zotero_key", "crypt_keys.sealed"} {
		if moved[key] != 1 {
			t.Errorf("%s: %d moved, want 1", key, moved[key])
		}
	}

	open := func(key, query, want string) {
		t.Helper()
		var sealed []byte
		if err := pool.QueryRow(ctx, query, uid).Scan(&sealed); err != nil {
			t.Fatal(err)
		}
		c := cols[key]
		box, _ := c.Box(m2)
		bind, _ := c.Context(id)
		got, err := box.Open(sealed, bind)
		if err != nil || string(got) != want {
			t.Errorf("%s after reseal: %q %v", key, got, err)
		}
	}
	open("users.totp_secret_enc", `SELECT totp_secret_enc FROM users WHERE id = $1`, "totp")
	open("users.totp_pending_enc", `SELECT totp_pending_enc FROM users WHERE id = $1`, "pending")
	open("user_office.zotero_key", `SELECT zotero_key FROM user_office WHERE user_id = $1`, "zotero")
	k2, _ := atrest.NewKeyring(pool, m2)
	if got, err := k2.ByID(ctx, keyID); err != nil || !bytes.Equal(got, fileKey) {
		t.Fatalf("at-rest key after reseal: %v", err)
	}

	// Again: nothing moves twice. With a third key nothing opens: every
	// value is named lost and none is changed.
	counts, err = reseal.Run(ctx, pool, reseal.Columns(), m1, m2)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range counts {
		if c.Moved != 0 || c.Lost != 0 {
			t.Errorf("second run: %+v", c)
		}
	}
	m3 := bytes.Repeat([]byte{3}, 32)
	counts, err = reseal.Run(ctx, pool, reseal.Columns(), m3, bytes.Repeat([]byte{4}, 32))
	if err != nil {
		t.Fatal(err)
	}
	lost := 0
	for _, c := range counts {
		lost += c.Lost
	}
	if lost != 4 {
		t.Errorf("with unknown keys %d lost, want 4", lost)
	}
	open("users.totp_secret_enc", `SELECT totp_secret_enc FROM users WHERE id = $1`, "totp")
}
