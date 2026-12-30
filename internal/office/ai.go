package office

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"hearth/internal/netguard"
	"hearth/internal/telemetry"
)

// The engine's gateway, kept until every deployed image has the AI Tools
// add-in, which asks Hearth's page instead (copilot.DocTask and the
// Copilot's chat; docs/decisions.md, "The Office editor's tools"); then
// this file, OFFICE_ENGINE_KEY and the engine's aiSettings go. Until then:
// the editor's former assistant (the hearth-ai plugin in the Hearth Office
// image now live) reaches a model only through the engine's own proxy (/ai-proxy),
// which checks the editing session's token and adds its provider key. That
// provider is this gateway: the engine's settings name Hearth's
// /api/v1/office/ai as an OpenAI-style provider with EngineKey as its key.
// Here Hearth checks that the admins have the assistant on, puts in the
// admins' model (so the model is Hearth's one setting, not the engine's),
// adds the LiteLLM key, which never leaves Hearth's server, and streams
// LiteLLM's answer back. So: browser -> engine -> Hearth -> LiteLLM, and
// nothing calls a provider directly. The switch and the model are the
// Copilot's settings (AssistantSettings), shared with the Copilot.

// maxAssistantRequest bounds what the engine may forward (the add-in cuts
// documents at 60,000 characters).
const maxAssistantRequest = 2 << 20

// EngineKeyOK says whether a presented key is the engine's (constant
// time). With no key configured nothing is accepted.
func (s *Service) EngineKeyOK(presented string) bool {
	return s.engKey != "" && subtle.ConstantTimeCompare([]byte(presented), []byte(s.engKey)) == 1
}

// assistantError is the OpenAI-shaped error the add-in shows.
func assistantError(status int, msg string) Reply {
	return Reply{Status: status, Header: map[string]string{}, JSON: map[string]any{"error": map[string]string{"message": msg}}}
}

// streamClient has no overall timeout: an answer is streamed for as long
// as the model writes. The request's context ends it.
var streamClient = &http.Client{Transport: telemetry.Transport("litellm", &http.Transport{DialContext: netguard.Dialer(30 * time.Second).DialContext, ForceAttemptHTTP2: true, ResponseHeaderTimeout: 2 * time.Minute})}

// assistantOn is the shared switch and model; off when no settings are
// wired in.
func (s *Service) assistantOn(ctx context.Context) (bool, string, error) {
	if s.ai == nil {
		return false, "", nil
	}
	return s.ai.OfficeAssistant(ctx)
}

// Assistant forwards one chat completion request to LiteLLM with the
// admins' model.
func (s *Service) Assistant(ctx context.Context, body io.Reader) (Reply, error) {
	on, model, err := s.assistantOn(ctx)
	if err != nil {
		return Reply{}, err
	}
	if !on || model == "" {
		return assistantError(http.StatusForbidden, "The assistant is switched off on this server"), nil
	}
	if s.llm.url == "" {
		return assistantError(http.StatusServiceUnavailable, "No model proxy is set up on this server"), nil
	}
	raw, err := io.ReadAll(io.LimitReader(body, maxAssistantRequest+1))
	if err != nil || len(raw) > maxAssistantRequest {
		return assistantError(http.StatusRequestEntityTooLarge, "The request is too large"), nil
	}
	var req map[string]any
	if json.Unmarshal(raw, &req) != nil {
		return assistantError(http.StatusBadRequest, "Not a chat request"), nil
	}
	req["model"] = model
	out, _ := json.Marshal(req)
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, s.llm.url+"/v1/chat/completions", bytes.NewReader(out))
	if err != nil {
		return Reply{}, err
	}
	hreq.Header.Set("Content-Type", "application/json")
	hreq.Header.Set("Authorization", "Bearer "+s.llm.key)
	resp, err := streamClient.Do(hreq)
	if err != nil {
		s.log.WarnContext(ctx, "office assistant: LiteLLM unreachable", "err", err)
		return assistantError(http.StatusBadGateway, "The model proxy cannot be reached"), nil
	}
	r := Reply{Status: resp.StatusCode, Header: map[string]string{}, Body: resp.Body, Length: -1}
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		r.Header["Content-Type"] = ct
	}
	return r, nil
}
