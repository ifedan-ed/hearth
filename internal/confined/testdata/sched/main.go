// Command sched is the idle priority's test subject (confined_test.go):
// it prints its own scheduling policy and niceness, "policy=5 nice=19"
// at the idle priority. Static and with no files to read, so it runs in
// the jail as well as outside it.
package main

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

func main() {
	attr, err := unix.SchedGetAttr(0, 0)
	if err != nil {
		fmt.Println("sched_getattr:", err)
		os.Exit(1)
	}
	// getpriority's raw answer is 20 - nice (the kernel avoids negative
	// returns).
	prio, err := unix.Getpriority(unix.PRIO_PROCESS, 0)
	if err != nil {
		fmt.Println("getpriority:", err)
		os.Exit(1)
	}
	fmt.Printf("policy=%d nice=%d\n", attr.Policy, 20-prio)
}
