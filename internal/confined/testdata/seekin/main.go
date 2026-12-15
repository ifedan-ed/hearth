// Command seekin is the test subject for Dir.Input (confined_test.go): it
// seeks in its stdin and prints what it reads there, then tries to open
// the same file by its path (os.Args[1]), which the jail must refuse.
package main

import (
	"fmt"
	"io"
	"os"
)

func main() {
	if _, err := os.Stdin.Seek(6, io.SeekStart); err != nil {
		fmt.Printf("seek refused: %v\n", err)
		return
	}
	b, err := io.ReadAll(os.Stdin)
	fmt.Printf("read %q %v\n", b, err)
	if _, err := os.ReadFile(os.Args[1]); err != nil {
		fmt.Println("path refused")
	} else {
		fmt.Println("path ok")
	}
}
