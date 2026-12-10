// Command audiogen writes the browser tests' audiobooks into a folder:
// an .m4b with chapters, tags and a cover, and a folder book's MP3
// parts with a cover picture (internal/audiometa/audiogen: silence with
// a tone at each chapter's start, the same bytes every time, no one's
// book).
//
//	go run ./scripts/audiogen DIR
//
// DIR gets lighthouse.m4b (five minutes, five chapters, a tone all
// through so it is nearly 5 MB, its movie box after the audio so a
// player must fetch the file's end before it starts) and tides/Part
// 1.mp3, Part 2.mp3, Part 10.mp3 (a minute each) with tides/cover.png.
package main

import (
	"fmt"
	"image/color"
	"os"
	"path/filepath"

	"hearth/internal/audiometa/audiogen"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: audiogen DIR")
		os.Exit(2)
	}
	dir := os.Args[1]
	write := func(name string, data []byte) {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	write("lighthouse.m4b", audiogen.M4B{
		Tags:    audiogen.Tags{Title: "The Lighthouse", Artist: "Ada Example", Composer: "Noor Reader", Cover: audiogen.PNG(600, 600, color.RGBA{R: 28, G: 78, B: 120, A: 255})},
		Seconds: 300,
		Chapters: []audiogen.Chapter{
			{Title: "Opening", Start: 0}, {Title: "The Stairs", Start: 60}, {Title: "The Lamp Room", Start: 120},
			{Title: "Storm", Start: 180}, {Title: "Morning", Start: 240},
		},
		Loud:     true,
		MoovLast: true,
	}.Bytes())
	tags := audiogen.Tags{Album: "Tides", Artist: "Ada Example", Composer: "Noor Reader"}
	for _, n := range []int{1, 2, 10} {
		t := tags
		t.Title = fmt.Sprintf("Tide %d", n)
		write(fmt.Sprintf("tides/Part %d.mp3", n), audiogen.MP3{Tags: t, Seconds: 60, Info: true}.Bytes())
	}
	write("tides/cover.png", audiogen.PNG(600, 600, color.RGBA{R: 150, G: 70, B: 40, A: 255}))
}
