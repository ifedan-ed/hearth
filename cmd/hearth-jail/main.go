// Command hearth-jail confines a program that does not confine itself
// (the typst compiler) and then becomes it: internal/confined's runner
// starts it with the job's folder, what else may be read, the limits and
// the program to run (confined.JailMain has the rules). Its limits-only
// mode ("limits") starts the engines that confine themselves (hearth-pdf,
// hearth-image), so their memory and file-size limits hold from their
// first instruction too.
//
// It is its own small binary, not Hearth's server run under another name,
// so that nothing but the jail's few packages initialises before the
// confinement: the server's package inits alone took about 13 ms on every
// compile. The image ships it beside /hearth (Dockerfile).
package main

import (
	"fmt"
	"os"

	"hearth/internal/confined"
)

func main() {
	err := confined.JailMain(os.Args[1:])
	// JailMain returns only when the program could not be started.
	fmt.Fprintln(os.Stderr, "hearth-jail:", err)
	os.Exit(126)
}
