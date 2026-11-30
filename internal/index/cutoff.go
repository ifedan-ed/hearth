package index

import "math"

// The meaning cutoff (docs/copilot-v2.md, "The meaning cutoff"): an
// embedding has no "no match", so the meaning finder keeps only parts at
// least this similar to the query (cosine), and a query about nothing
// the person holds finds nothing by meaning. The words still find what
// they find: the fused search never drops a word or title hit for it.
//
// Each model's scores sit in their own range, so the cutoff is the
// model's: stored with the model setting (index_settings.embed_min_score)
// and set with it. Calibrated holds what `copilot-eval cutoffbench`
// measured on the evaluation for the models Hearth knows (the highest
// cutoff at which no question's answer leaves the first ten, less a
// margin); the admin screen fills it in when such a model is chosen.
// A model not listed has none until the admin sets one (0: every part
// kept); it is never guessed.

// Calibrated are the measured cutoffs by LiteLLM model name
// (docs/performance.md, "The meaning cutoff").
var Calibrated = map[string]float64{
	// bge-m3 (1 024 dimensions) through either provider: the same model,
	// scores within 0.001 of each other. Answers found score 0.448 and up;
	// off-corpus queries up to 0.457 (the model's scores are close
	// together), so 6 of the 30 still get a part back at 0.43.
	"cloudflare-bge-m3": 0.43,
	"openrouter-bge-m3": 0.43,
}

// roundScore keeps a stored cutoff (a real) as it was typed: 0.42, not
// 0.41999998.
func roundScore(f float32) float64 {
	return math.Round(float64(f)*1000) / 1000
}
