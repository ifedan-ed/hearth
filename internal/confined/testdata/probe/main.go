// Command probe is the jail's test subject (jail_test.go): it tries what
// a hostile document would want a compiler to do and prints one line per
// attempt, "name ok" or "name refused: <error>".
package main

import (
	"fmt"
	"net"
	"os"
	"os/exec"
)

func try(name string, err error) {
	if err != nil {
		fmt.Printf("%s refused: %v\n", name, err)
		return
	}
	fmt.Printf("%s ok\n", name)
}

func main() {
	// os.Args: the outside file, the readable folder's file, a TCP address,
	// then a folder the job may only list, a file in it the job may read
	// and one it may not.
	_, err := os.ReadFile(os.Args[1])
	try("read-outside", err)
	_, err = os.ReadFile(os.Args[2])
	try("read-allowed", err)
	try("write-inside", os.WriteFile("inside.txt", []byte("x"), 0o600))
	try("write-outside", os.WriteFile(os.Args[1]+".new", []byte("x"), 0o600))
	c, err := net.Dial("tcp", os.Args[3])
	if err == nil {
		c.Close()
	}
	try("connect", err)
	// The standard streams are passed on, so starting the program is the
	// only thing tried (a nil one would open /dev/null first).
	cmd := exec.Command("/bin/true")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	try("run", cmd.Run())
	_, err = os.ReadFile("/proc/1/environ")
	try("read-proc", err)
	if len(os.Args) > 6 {
		_, err = os.ReadDir(os.Args[4])
		try("list-folder", err)
		_, err = os.ReadFile(os.Args[5])
		try("read-named-file", err)
		_, err = os.ReadFile(os.Args[6])
		try("read-unnamed-file", err)
	}
}
