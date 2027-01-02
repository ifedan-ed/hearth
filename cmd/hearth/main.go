// Command hearth is Hearth: the web app, the API and the commands to run
// them, in one binary.
//
//	hearth                  serve (the same as hearth serve)
//	hearth serve            migrate the database, then serve
//	hearth migrate          only migrate the database
//	hearth openapi          print the OpenAPI document (no settings needed)
//	hearth user create ...  create an account; the password is read from stdin
//	hearth user delete ...  delete an account with its files, shares and sessions
//	hearth mail native set --username NAME --address SERVER < password
//	                        connect a person's own Hearth Mail address as their
//	                        native mailbox (idempotent; cmd/hearth/mail.go)
//	hearth mail native remove --username NAME
//	                        disconnect it (the person cannot)
//	hearth crypt rotate ... a new at-rest key for one owner (cmd/hearth/crypt.go)
//	hearth crypt reseal ... move the at-rest keys to a new master key
//	hearth office set ...   the Office engine and its addresses (cmd/hearth/office.go)
//	hearth office show      the Office engine, its addresses and whether it answers
//	hearth copilot set ...  the Copilot's switches and model (cmd/hearth/copilot.go)
//	hearth copilot show     the Copilot's switches and model
//	hearth digest preview --to ADDRESS
//	                        send the weekly summary for admins to one address now
//	hearth digest show      the weekly summary's settings and recipients
//	hearth sync new-epoch   every storage gets a new sync epoch (after a
//	                        database restore; cmd/hearth/sync.go)
//	hearth sync status      the sync feed's heads, markers and files still
//	                        without a content hash
//	hearth sync changes --user NAME --mount ID [--cursor C]
//	                        read one mount's sync feed as that person sees it
//	                        (a check; prints JSON)
//	hearth sync intents     file operations recovery cannot finish, and why
//	hearth sync settle --intent ID [--drop]
//	                        finish one again, or give it up (docs/sync-server.md 12)
//	hearth signing unfinished
//	                        list signing requests whose record, copies or
//	                        completion are missing (only reads;
//	                        cmd/hearth/signing.go)
//	hearth signing finish (--request ID | --all)
//	                        do that missing work now
//	hearth notes reindex (--user NAME | --all)
//	                        build the Notes index again from the files
//	                        (cmd/hearth/notes.go)
//	hearth notes migrate --user NAME [--apply | --undo [--run ID]]
//	                        a person's notebooks to syntax v2; a dry run
//	                        unless --apply
//	hearth dict import SOURCE [--version V] (FILE | -)
//	                        replace one of Look up's dictionaries (WordNet,
//	                        a Wiktionary extract) with a published file
//	                        (cmd/hearth/dict.go, internal/dict)
//	hearth dict show        the dictionaries imported and their editions
//	hearth backup run|test|status|kit
//	                        the server's backup now, its restore test, its
//	                        state, its restore kit (cmd/hearth/backup.go)
//	hearth backup restore-key --kit F [--place P] --identity F --out F
//	                        the master key back from the backup's copy
//	hearth backup restore-server --kit F [--place P] [--run ID] [--vaultwarden-dir D]
//	                        a whole backup into this server's empty
//	                        database and file store; --look-back makes it a
//	                        copy to read, which sends nothing
//	hearth backup look-back-password --username NAME
//	                        a password that signs an administrator in to
//	                        such a copy once
//	hearth audit export --what log|reads --from D --to D [--format csv|jsonl]
//	                        the audit log or the audit of reads, to stdout
//	hearth audit verify [--file F]
//	                        check the audit log's hash chain (or an export)
//	hearth new-account-folders set NAME... | set --none | show
//	                        the folders every new account starts with
//	                        (cmd/hearth/newfolders.go, internal/starterfolders)
//	hearth passkeys check   whether passkeys work in the phone apps at
//	                        PUBLIC_URL, seen from outside
//	                        (cmd/hearth/passkeys.go)
//	hearth releases link --app A --platform P [--build N] [--days D]
//	                        a link to one of the apps' own builds, for a few
//	                        days (cmd/hearth/releases.go)
//	hearth healthcheck      exit 0 if the server on LISTEN answers /healthz
//	hearth stop-budget --json
//	                        what a stop waits for after SHUTDOWN_SECONDS,
//	                        per role (internal/stopping), as JSON
//
// Settings come from the environment (internal/config; docs/manual/admin/configuration.md).
package main

import (
	"fmt"
	"os"
	"strings"

	"hearth/internal/observe"
)

// noArgs adapts a command that takes no arguments to the table's shape.
func noArgs(f func() error) func([]string) error {
	return func([]string) error { return f() }
}

// commands is every subcommand, in the order the unknown-command message
// lists them. One table both dispatches and names them, so the message
// cannot leave one out (it once missed sync). Not here: `hearth
// pdf-process`, which the server starts for itself (internal/preview,
// pdfworker.go).
var commands = []struct {
	name string
	run  func(args []string) error
}{
	{"serve", noArgs(serve)},
	{"migrate", noArgs(migrateOnly)},
	{"openapi", noArgs(printOpenAPI)},
	{"user", userCommand},
	{"mail", mailCommand},
	{"crypt", cryptCommand},
	{"office", officeCommand},
	{"copilot", copilotCommand},
	{"index", indexCommand},
	{"digest", digestCommand},
	{"audit", auditCommand},
	{"sync", syncCommand},
	{"signing", signingCommand},
	{"notes", notesCommand},
	{"dict", dictCommand},
	{"immich", immichLinkCommand},
	{"new-account-folders", newFoldersCommand},
	{"backup", backupCommand},
	{"passkeys", passkeysCommand},
	{"releases", releasesCommand},
	{"healthcheck", noArgs(healthcheck)},
	{"stop-budget", stopBudget},
}

// run finds cmd in the table and runs it with args. Only the server logs to
// stdout; a command's stdout is its answer alone.
func run(cmd string, args []string) error {
	if cmd != "serve" {
		observe.LogToStderr()
	}
	names := make([]string, len(commands))
	for i, c := range commands {
		if c.name == cmd {
			return c.run(args)
		}
		names[i] = c.name
	}
	return fmt.Errorf("unknown command %q (%s)", cmd, strings.Join(names, ", "))
}

func main() {
	args := os.Args[1:]
	cmd := "serve"
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	if err := run(cmd, args); err != nil {
		fmt.Fprintln(os.Stderr, "hearth:", err)
		os.Exit(1)
	}
}
