// Command bigdata is the memory limit's test subject (confined_test.go):
// a static program whose own zeroed data (bss) is 256 MB, so the kernel
// must find room for it while loading the program, before its first
// instruction. Under a smaller memory limit set before the execve the
// program never starts; it prints "ran" only when it was loaded without
// one.
package main

import (
	"fmt"
	"os"
)

// big is only read, never written: it is there to be counted at load
// (read through a value the compiler cannot know, so it is kept).
var big [256 << 20]byte

func main() {
	fmt.Println("ran", big[os.Getpid()%len(big)])
}
