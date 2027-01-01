package office

import "context"

// assistantOn is the shared switch and model of the editor's AI Tools
// (the Copilot's settings: AssistantSettings); off when no settings are
// wired in. The tools ask Hearth's own page, never the engine
// (docs/decisions.md, "The Office editor's tools").
func (s *Service) assistantOn(ctx context.Context) (bool, string, error) {
	if s.ai == nil {
		return false, "", nil
	}
	return s.ai.OfficeAssistant(ctx)
}
