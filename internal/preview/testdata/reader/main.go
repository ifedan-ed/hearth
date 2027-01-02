// Command reader is a program that reads PDFs and does nothing else: the
// tests build it static, as the image's Hearth is, because the jail runs
// no other kind and a test's own binary is not always one. It draws the PDF
// at its first argument and prints the picture's type; its second is the
// jail program.
package main

import (
	"context"
	"fmt"
	"os"

	"hearth/internal/preview"
)

func main() {
	g := preview.New(preview.Config{Jail: os.Args[2]})
	st, err := os.Stat(os.Args[1])
	if err == nil {
		var kind string
		_, kind, err = g.Generate(context.Background(), "application/pdf", preview.FileSource{Path: os.Args[1], Len: st.Size()}, 100, 100)
		fmt.Println(kind)
	}
	if cerr := g.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
