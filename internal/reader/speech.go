package reader

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"hearth/internal/llm"
)

// speech is the readers' side of LiteLLM (internal/llm): the
// text-to-speech models and /audio/speech, the only way Hearth reaches a
// speech model. The audio streams on as it comes.
type speech struct{ c *llm.Client }

func newSpeech(baseURL, key string) *speech { return &speech{c: llm.New(baseURL, key)} }

// Models lists the speech models LiteLLM offers (mode audio_speech),
// sorted, with each one's voices when its family is known (voices.go).
func (c *speech) Models(ctx context.Context) ([]SpeechModel, error) {
	infos, err := c.c.Infos(ctx, llm.ModeSpeech)
	if err != nil {
		return nil, err
	}
	out := make([]SpeechModel, len(infos))
	for i, m := range infos {
		out[i] = SpeechModel{Name: m.Name, Voices: []Voice{}}
		if f := familyOf(m.Upstream); f != nil {
			out[i].Voices = f.voices
		}
	}
	return out, nil
}

// family is a model's voice family from LiteLLM's kept model list (no
// request on the way of a sentence once the list has been fetched); nil
// when unknown.
func (c *speech) family(ctx context.Context, model string) (*family, error) {
	m, _, err := c.c.Kept(ctx, model)
	if err != nil {
		return nil, err
	}
	return familyOf(m.Upstream), nil
}

// modelError is speech LiteLLM or the model behind it refused, with the
// reason it gave (shortened), for the person to see.
type modelError struct {
	Status int
	Reason string
}

func (e *modelError) Error() string { return fmt.Sprintf("HTTP %d: %s", e.Status, e.Reason) }

// Speak asks for text spoken in a voice, as format (mp3 or wav), and
// returns the audio as it arrives. The caller closes it.
func (c *speech) Speak(ctx context.Context, model, voice, format, text string) (io.ReadCloser, string, error) {
	body, _ := json.Marshal(map[string]string{"model": model, "voice": voice, "input": text, "response_format": format})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.c.URL("/audio/speech"), bytes.NewReader(body))
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.c.DoStream(req)
	if err != nil {
		return nil, "", &modelError{Status: http.StatusBadGateway, Reason: "LiteLLM did not answer"}
	}
	if resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
		return nil, "", &modelError{Status: resp.StatusCode, Reason: llm.Reason(data)}
	}
	ctype := resp.Header.Get("Content-Type")
	if !strings.HasPrefix(ctype, "audio/") {
		ctype = "audio/mpeg"
		if format == "wav" {
			ctype = "audio/wav"
		}
	}
	return resp.Body, ctype, nil
}
