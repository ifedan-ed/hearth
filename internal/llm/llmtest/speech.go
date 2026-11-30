package llmtest

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
)

// SpeechModel is one of the stand-in's speech models.
type SpeechModel struct {
	Name, Upstream string
	Voices         []string
}

// Speech are the stand-in's speech models: each name, the model LiteLLM
// would say it calls (litellm_params.model, by which read aloud finds a
// model's voices), and the voices it takes (nil: any but "nobody"). The
// first is named as the live default is, so the reader's settings show
// it as on live; the second is of no family Hearth knows, so its voice
// is typed and tried when saved.
var Speech = []SpeechModel{
	{"openrouter-kokoro-82m-tts", "openai/hexgrad/kokoro-82m", nil},
	{"standin-voice-tts", "openai/standin/voice-1", []string{"alto", "tenor"}},
}

// speechInfo is /model/info's entries for Speech.
func speechInfo() []map[string]any {
	var out []map[string]any
	for _, m := range Speech {
		out = append(out, map[string]any{"model_name": m.Name, "litellm_params": map[string]any{"model": m.Upstream},
			"model_info": map[string]any{"mode": "audio_speech"}})
	}
	return out
}

// speak answers /audio/speech: silence as WAV, 40 ms a character (at
// least half a second), so the browser plays it and a sentence takes a
// moment, as a real one does; or the refusal a provider sends for a
// voice it does not have.
func speak(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Model string `json:"model"`
		Voice string `json:"voice"`
		Input string `json:"input"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"error":{"message":"bad speech request"}}`, http.StatusBadRequest)
		return
	}
	i := slices.IndexFunc(Speech, func(m SpeechModel) bool { return m.Name == req.Model })
	if i < 0 {
		http.Error(w, `{"error":{"message":"no such model"}}`, http.StatusBadRequest)
		return
	}
	if v := Speech[i].Voices; (v == nil && req.Voice == "nobody") || (v != nil && !slices.Contains(v, req.Voice)) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		msg := fmt.Sprintf("litellm.BadRequestError: OpenAIException - Unknown voice %q.\n\nLiteLLM: model group %s failed", req.Voice, req.Model)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": msg}})
		return
	}
	ms := max(500, 40*len([]rune(req.Input)))
	w.Header().Set("Content-Type", "audio/wav")
	_, _ = w.Write(Silence(ms))
}

// Silence is a WAV file of ms milliseconds of silence (8 kHz, 16-bit,
// mono).
func Silence(ms int) []byte {
	const rate = 8000
	n := rate * ms / 1000 * 2
	var b bytes.Buffer
	b.WriteString("RIFF")
	_ = binary.Write(&b, binary.LittleEndian, uint32(36+n))
	b.WriteString("WAVEfmt ")
	for _, v := range []any{uint32(16), uint16(1), uint16(1), uint32(rate), uint32(rate * 2), uint16(2), uint16(16)} {
		_ = binary.Write(&b, binary.LittleEndian, v)
	}
	b.WriteString("data")
	_ = binary.Write(&b, binary.LittleEndian, uint32(n))
	b.Write(make([]byte, n))
	return b.Bytes()
}
