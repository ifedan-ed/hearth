package main

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/livekit/server-sdk-go/v2/pkg/oggreader"
)

// What a caller hears: short recordings in Ogg Opus (prompts/, made once
// with scripts in docs/plans/talk-livekit.md, "Prompts"), read into Opus
// packets at start and sent as they are, so the agent never encodes audio.

// Prompt is one recording, by its file's name.
type Prompt string

// The prompts, in the order a call meets them.
const (
	PromptWelcome      Prompt = "welcome"       // enter the meeting's PIN, then hash
	PromptWrong        Prompt = "wrong"         // that PIN is not right, try again
	PromptWaiting      Prompt = "waiting"       // please wait, someone will let you in
	PromptStillWaiting Prompt = "still-waiting" // still waiting
	PromptBlocked      Prompt = "blocked"       // too many tries, goodbye
	PromptRefused      Prompt = "refused"       // you were not let in, goodbye
	PromptEnded        Prompt = "ended"         // the meeting has ended, goodbye
	PromptNoPin        Prompt = "no-pin"        // no PIN was entered, goodbye
	PromptTrouble      Prompt = "trouble"       // something went wrong, call again
)

var allPrompts = []Prompt{PromptWelcome, PromptWrong, PromptWaiting, PromptStillWaiting, PromptBlocked, PromptRefused, PromptEnded, PromptNoPin, PromptTrouble}

//go:embed prompts/*.ogg
var promptFiles embed.FS

// Frame is one Opus packet and how long it plays.
type Frame struct {
	Data []byte
	Dur  time.Duration
}

// Clips are the prompts as Opus packets.
type Clips map[Prompt][]Frame

// LoadClips reads every prompt; a missing or broken one stops the start.
func LoadClips() (Clips, error) {
	out := Clips{}
	for _, p := range allPrompts {
		raw, err := promptFiles.ReadFile("prompts/" + string(p) + ".ogg")
		if err != nil {
			return nil, err
		}
		frames, err := opusFrames(raw)
		if err != nil {
			return nil, fmt.Errorf("prompt %s: %w", p, err)
		}
		out[p] = frames
	}
	return out, nil
}

// opusFrames reads an Ogg Opus file's audio packets (its two header
// packets are read by the reader itself).
func opusFrames(raw []byte) ([]Frame, error) {
	r, h, err := oggreader.NewOggReader(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	if h.SampleRate == 0 {
		return nil, errors.New("not Opus")
	}
	var out []Frame
	for {
		pkt, err := r.ReadPacket()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		d, err := oggreader.ParsePacketDuration(pkt)
		if err != nil {
			return nil, err
		}
		out = append(out, Frame{Data: pkt, Dur: d})
	}
	if len(out) == 0 {
		return nil, errors.New("no audio")
	}
	return out, nil
}

// Length is how long the clip plays.
func Length(fs []Frame) time.Duration {
	var d time.Duration
	for _, f := range fs {
		d += f.Dur
	}
	return d
}
