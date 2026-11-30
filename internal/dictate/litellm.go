package dictate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"

	"hearth/internal/llm"
)

// litellm is Dictate's side of LiteLLM (internal/llm): the speech models
// and /audio/transcriptions, the only way Hearth reaches a speech model.
// A transcription goes on llm's short client (30 s): a segment is a few
// seconds of speech, and a model that takes longer is failing while the
// person waits for their words.
type litellm struct{ c *llm.Client }

func newLiteLLM(baseURL, key string) *litellm { return &litellm{c: llm.New(baseURL, key)} }

// Models lists the speech-to-text models LiteLLM offers (mode
// audio_transcription), so a model added to LiteLLM shows up here without
// a change to Hearth (the key is never limited to a model list).
func (c *litellm) Models(ctx context.Context) ([]string, error) {
	return c.c.Models(ctx, llm.ModeTranscription)
}

// modelError is a transcription LiteLLM or the model behind it refused
// or failed, with the reason it gave (shortened), for the person to see.
type modelError struct {
	Status int
	Reason string
}

func (e *modelError) Error() string { return fmt.Sprintf("HTTP %d: %s", e.Status, e.Reason) }

// Transcribe sends one WAV segment to /audio/transcriptions and returns
// the text. The audio exists only in this request's memory: it is never
// written anywhere, and is gone when the call returns.
func (c *litellm) Transcribe(ctx context.Context, model, language string, wav []byte) (string, error) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	_ = w.WriteField("model", model)
	_ = w.WriteField("language", language)
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", `form-data; name="file"; filename="speech.wav"`)
	h.Set("Content-Type", "audio/wav")
	part, err := w.CreatePart(h)
	if err != nil {
		return "", err
	}
	if _, err := part.Write(wav); err != nil {
		return "", err
	}
	if err := w.Close(); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.c.URL("/audio/transcriptions"), &body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	resp, err := c.c.Do(req)
	if err != nil {
		return "", &modelError{Status: http.StatusBadGateway, Reason: "LiteLLM did not answer"}
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", &modelError{Status: http.StatusBadGateway, Reason: "LiteLLM's answer was cut off"}
	}
	if resp.StatusCode != http.StatusOK {
		return "", &modelError{Status: resp.StatusCode, Reason: llm.Reason(data)}
	}
	var out struct {
		Text *string `json:"text"`
	}
	if err := json.Unmarshal(data, &out); err != nil || out.Text == nil {
		return "", &modelError{Status: http.StatusBadGateway, Reason: "the answer had no text"}
	}
	return *out.Text, nil
}
