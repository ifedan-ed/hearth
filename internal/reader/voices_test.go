package reader

import (
	"bytes"
	"context"
	"io"
	"os"
	"strings"
	"testing"
)

// TestFamilies: every speech model Hearth's LiteLLM offered on
// 2026-11-27 finds its family by the model it really calls, or none
// where the voices are not known; each family's voices are distinct and
// labelled.
func TestFamilies(t *testing.T) {
	cases := map[string]string{
		"openai/hexgrad/kokoro-82m":              "af_heart",
		"openai/deepgram/aura-2":                 "aura-2-thalia-en",
		"openai/canopylabs/orpheus-v1-english":   "autumn",
		"openai/canopylabs/orpheus-arabic-saudi": "fahad",
		"openai/canopylabs/orpheus-3b-0.1-ft":    "tara",
		"openai/sesame/csm-1b":                   "read_speech_a",
		"openai/gpt-4o-mini-tts":                 "alloy",
		"openai/tts-1":                           "alloy",
		"openai/tts-1-hd":                        "alloy",
		"gemini/gemini-2.5-flash-preview-tts":    "Kore",
		"openai/google/gemini-3.8-flash-tts":     "Kore",
		// Voices not known: typed and tried.
		"openai/elevenlabs/eleven-multilingual-v2": "",
		"openai/fish-audio/s2.1-pro":               "",
		"openai/microsoft/mai-voice-2-flash":       "",
		"openai/x-ai/grok-voice-tts-1.0":           "",
		"":                                         "",
	}
	for up, first := range cases {
		f := familyOf(up)
		if first == "" {
			if f != nil {
				t.Errorf("%q: a family, want none", up)
			}
			continue
		}
		if f == nil || f.voices[0].ID != first {
			t.Errorf("%q: family %v, want one starting %s", up, f, first)
			continue
		}
		seen := map[string]bool{}
		for _, v := range f.voices {
			if seen[v.ID] || v.Label == "" || strings.HasSuffix(v.Label, ", ") {
				t.Errorf("%q: voice %+v repeated or badly labelled", up, v)
			}
			seen[v.ID] = true
		}
		if f.format != "mp3" && f.format != "wav" {
			t.Errorf("%q: format %q", up, f.format)
		}
	}
	if f := familyOf("OpenAI/HexGrad/Kokoro-82M"); f == nil || len(f.voices) != 54 || !f.knows("bm_george") || f.knows("nova") {
		t.Fatal("Kokoro's 54 voices, matched in any case")
	}
	if l := familyOf("openai/deepgram/aura-2").voices[0].Label; l != "Thalia, English" {
		t.Fatalf("Aura label %q", l)
	}
	if familyOf("openai/gpt-4o-mini-tts").knows("verse") == false || familyOf("openai/tts-1").knows("verse") {
		t.Fatal("verse is gpt-4o-mini-tts's only")
	}
}

// TestCatalogueLive speaks one short word in every listed voice of every
// model the real LiteLLM offers whose family is known, and fails on any
// voice refused: the lists are kept true to the providers. It costs a
// little, so it runs only when asked: READER_LIVE_LITELLM_URL and
// READER_LIVE_LITELLM_KEY_FILE. A model failing for another reason
// (credits, an endpoint gone) is reported, not failed.
func TestCatalogueLive(t *testing.T) {
	url, keyFile := os.Getenv("READER_LIVE_LITELLM_URL"), os.Getenv("READER_LIVE_LITELLM_KEY_FILE")
	if url == "" || keyFile == "" {
		t.Skip("needs READER_LIVE_LITELLM_URL and READER_LIVE_LITELLM_KEY_FILE")
	}
	key, err := os.ReadFile(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	sp := newSpeech(url, string(bytes.TrimSpace(key)))
	ctx := context.Background()
	infos, err := sp.c.Infos(ctx, "audio_speech")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range infos {
		f := familyOf(m.Upstream)
		if f == nil {
			continue
		}
		refused, spoken := 0, 0
		for _, v := range f.voices {
			body, _, err := sp.Speak(ctx, m.Name, v.ID, f.format, "Hi.")
			if err != nil {
				me, _ := err.(*modelError)
				if me != nil && strings.Contains(strings.ToLower(me.Reason), "voice") {
					t.Errorf("%s refused %s: %s", m.Name, v.ID, me.Reason)
					refused++
					continue
				}
				t.Logf("%s: not checked (%v)", m.Name, err)
				break
			}
			n, _ := io.Copy(io.Discard, body)
			body.Close()
			if n == 0 {
				t.Errorf("%s %s: no audio", m.Name, v.ID)
			}
			spoken++
		}
		t.Logf("%s (%s): %d voices, %d spoken, %d refused", m.Name, m.Upstream, len(f.voices), spoken, refused)
	}
}
