// Package importkit holds what every importer shares: the pieces that are
// not about any one source. `hearth import nextcloud` (internal/ncimport)
// and `hearth import immich` (internal/photoimport) are built on it, and
// the later photo importers (Google Takeout, Apple archives, plain
// folders; docs/photos.md section 9) are meant to be.
//
//   - The ledger (ledger.go, table import_items): what an earlier run
//     copied, so a rerun copies nothing twice, finishes what an
//     interrupted run began, and sees what the person changed since.
//   - Decide (decide.go): the one place the rules live ("never copy
//     twice, never overwrite what a person changed"), so every importer
//     and every kind follows the same rules.
//   - The report (report.go): per kind what was copied, updated, left
//     unchanged, found already present, skipped and failed, with reasons,
//     bytes and time; text for a person, JSON for a machine.
//   - The read-only client (client.go): one transport that lets through
//     only the requests a policy names, before the network, whatever code
//     asks; few requests at once; 429 and 503 waited out.
//   - The ranged reader (ranged.go): large files in pieces, so a dropped
//     connection costs one piece and nothing is held in memory.
//   - The byte budget (budget.go, --max-bytes) and the room check
//     (room.go: quota and free disk before anything is copied).
//
// It was moved out of internal/ncimport without changing what it does, so
// there is one implementation of each, not one per importer.
package importkit
