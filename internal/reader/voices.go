package reader

import (
	"strings"
	"unicode"
)

// The voices of the speech models Hearth knows, so the settings offer a
// list to pick from instead of a box to type a name into. A model is
// matched by what LiteLLM says it really is (/model/info's
// litellm_params.model, "openai/hexgrad/kokoro-82m"), never by the name
// an admin gave it in LiteLLM, so a renamed route still finds its voices.
// A model of no known family keeps a typed voice name, which is tried
// once through LiteLLM when it is saved (Service.tryVoice).
//
// The lists were taken from the providers' own refusals of an unknown
// voice through Hearth's LiteLLM (2026-11-27), which name every voice
// they take, and each voice was then spoken once (TestCatalogueLive).

// Voice is one voice a model reads in: its name as the model takes it,
// and how the settings show it.
type Voice struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// family is a kind of speech model whose voices are known.
type family struct {
	// match says whether an upstream model (lower case) is of this family.
	match func(upstream string) bool
	// voices in the order the settings list them, the best first.
	voices []Voice
	// format is the audio asked for: "mp3", or "wav" for the models that
	// make nothing else (Groq's Orpheus, Gemini's speech).
	format string
}

// kokoroLangs names Kokoro's voices' first letter: the language and
// accent (hexgrad/Kokoro-82M VOICES.md).
var kokoroLangs = map[byte]string{
	'a': "American English", 'b': "British English", 'j': "Japanese", 'z': "Mandarin Chinese",
	'e': "Spanish", 'f': "French", 'h': "Hindi", 'i': "Italian", 'p': "Brazilian Portuguese",
}

// kokoroVoice labels a Kokoro voice ("af_heart": "Heart, American
// English, woman") from its name's letters.
func kokoroVoice(id string) Voice {
	who := "man"
	if id[1] == 'f' {
		who = "woman"
	}
	return Voice{ID: id, Label: title(id[3:]) + ", " + kokoroLangs[id[0]] + ", " + who}
}

// auraLangs names the language ending a Deepgram Aura voice's name.
var auraLangs = map[string]string{"en": "English", "es": "Spanish", "fr": "French", "de": "German", "it": "Italian", "nl": "Dutch", "ja": "Japanese"}

// auraVoice labels a Deepgram Aura 2 voice ("aura-2-thalia-en": "Thalia,
// English").
func auraVoice(id string) Voice {
	parts := strings.Split(id, "-")
	return Voice{ID: id, Label: title(parts[2]) + ", " + auraLangs[parts[3]]}
}

// plain labels a voice by its name alone, capitalised, "_" as a space.
func plain(id string) Voice { return Voice{ID: id, Label: title(strings.ReplaceAll(id, "_", " "))} }

func title(s string) string {
	r := []rune(s)
	if len(r) > 0 {
		r[0] = unicode.ToUpper(r[0])
	}
	return string(r)
}

// voices labels a space-separated list of voice names.
func voices(label func(string) Voice, ids string) []Voice {
	var out []Voice
	for _, id := range strings.Fields(ids) {
		out = append(out, label(id))
	}
	return out
}

// lastPart is an upstream model's own name without its provider path
// ("openai/canopylabs/orpheus-v1-english": "orpheus-v1-english").
func lastPart(upstream string) string { return upstream[strings.LastIndex(upstream, "/")+1:] }

// openAIVoices are OpenAI's speech voices; gpt-4o-mini-tts reads in four
// more.
const openAIVoices = "alloy ash coral echo fable nova onyx sage shimmer"

var families = []family{
	{match: func(u string) bool { return strings.Contains(u, "kokoro") }, format: "mp3", voices: voices(kokoroVoice,
		"af_heart af_bella af_nicole af_sarah af_nova af_alloy af_aoede af_jessica af_kore af_river af_sky "+
			"am_michael am_adam am_echo am_eric am_fenrir am_liam am_onyx am_puck am_santa "+
			"bf_emma bf_isabella bf_alice bf_lily bm_george bm_lewis bm_daniel bm_fable "+
			"ef_dora em_alex em_santa ff_siwis hf_alpha hf_beta hm_omega hm_psi if_sara im_nicola "+
			"jf_alpha jf_gongitsune jf_nezumi jf_tebukuro jm_kumo pf_dora pm_alex pm_santa "+
			"zf_xiaobei zf_xiaoni zf_xiaoxiao zf_xiaoyi zm_yunjian zm_yunxi zm_yunxia zm_yunyang")},
	{match: func(u string) bool { return lastPart(u) == "gpt-4o-mini-tts" }, format: "mp3",
		voices: voices(plain, openAIVoices+" ballad verse marin cedar")},
	{match: func(u string) bool { l := lastPart(u); return l == "tts-1" || l == "tts-1-hd" }, format: "mp3",
		voices: voices(plain, openAIVoices)},
	{match: func(u string) bool { return strings.Contains(u, "deepgram/aura-2") }, format: "mp3", voices: voices(auraVoice,
		"aura-2-thalia-en aura-2-andromeda-en aura-2-apollo-en aura-2-arcas-en aura-2-aries-en aura-2-amalthea-en "+
			"aura-2-asteria-en aura-2-athena-en aura-2-atlas-en aura-2-aurora-en aura-2-callista-en aura-2-cora-en "+
			"aura-2-cordelia-en aura-2-delia-en aura-2-draco-en aura-2-electra-en aura-2-harmonia-en aura-2-helena-en "+
			"aura-2-hera-en aura-2-hermes-en aura-2-hyperion-en aura-2-iris-en aura-2-janus-en aura-2-juno-en "+
			"aura-2-jupiter-en aura-2-luna-en aura-2-mars-en aura-2-minerva-en aura-2-neptune-en aura-2-odysseus-en "+
			"aura-2-ophelia-en aura-2-orion-en aura-2-orpheus-en aura-2-pandora-en aura-2-phoebe-en aura-2-pluto-en "+
			"aura-2-saturn-en aura-2-selene-en aura-2-theia-en aura-2-vesta-en aura-2-zeus-en "+
			"aura-2-agathe-fr aura-2-hector-fr "+
			"aura-2-agustina-es aura-2-alvaro-es aura-2-antonia-es aura-2-aquila-es aura-2-carina-es aura-2-celeste-es "+
			"aura-2-diana-es aura-2-estrella-es aura-2-gloria-es aura-2-javier-es aura-2-luciano-es aura-2-nestor-es "+
			"aura-2-olivia-es aura-2-selena-es aura-2-silvia-es aura-2-sirio-es aura-2-valerio-es "+
			"aura-2-aurelia-de aura-2-elara-de aura-2-fabian-de aura-2-julius-de aura-2-kara-de aura-2-lara-de aura-2-viktoria-de "+
			"aura-2-cesare-it aura-2-cinzia-it aura-2-demetra-it aura-2-dionisio-it aura-2-elio-it aura-2-flavio-it "+
			"aura-2-livia-it aura-2-maia-it aura-2-melia-it "+
			"aura-2-beatrix-nl aura-2-cornelia-nl aura-2-daphne-nl aura-2-hestia-nl aura-2-lars-nl aura-2-leda-nl "+
			"aura-2-rhea-nl aura-2-roman-nl aura-2-sander-nl "+
			"aura-2-ama-ja aura-2-ebisu-ja aura-2-fujin-ja aura-2-izanami-ja aura-2-uzume-ja")},
	// Groq's Orpheus answers in WAV only.
	{match: func(u string) bool { return lastPart(u) == "orpheus-v1-english" }, format: "wav",
		voices: voices(plain, "autumn diana hannah austin daniel troy")},
	{match: func(u string) bool { return lastPart(u) == "orpheus-arabic-saudi" }, format: "wav",
		voices: voices(plain, "fahad sultan noura lulwa aisha abdullah")},
	{match: func(u string) bool { return strings.HasPrefix(lastPart(u), "orpheus-3b") }, format: "mp3",
		voices: voices(plain, "tara leah jess leo dan mia zac zoe")},
	{match: func(u string) bool { return lastPart(u) == "csm-1b" }, format: "mp3",
		voices: voices(plain, "read_speech_a read_speech_b read_speech_c read_speech_d conversational_a conversational_b")},
	// Gemini's speech models (Google's own or through OpenRouter) make
	// raw PCM, which LiteLLM hands on as WAV.
	{match: func(u string) bool { return strings.Contains(u, "gemini") && strings.Contains(u, "tts") }, format: "wav", voices: voices(plain,
		"Kore Puck Zephyr Charon Fenrir Leda Orus Aoede Callirrhoe Autonoe Enceladus Iapetus Umbriel Algieba Despina "+
			"Erinome Algenib Rasalgethi Laomedeia Achernar Alnilam Schedar Gacrux Pulcherrima Achird Zubenelgenubi "+
			"Vindemiatrix Sadachbia Sadaltager Sulafat")},
}

// familyOf is the family of an upstream model, or nil when its voices
// are not known.
func familyOf(upstream string) *family {
	u := strings.ToLower(strings.TrimSpace(upstream))
	if u == "" {
		return nil
	}
	for i := range families {
		if families[i].match(u) {
			return &families[i]
		}
	}
	return nil
}

// knows says whether a voice is one of the family's.
func (f *family) knows(voice string) bool {
	for _, v := range f.voices {
		if v.ID == voice {
			return true
		}
	}
	return false
}

// SpeechModel is a speech model LiteLLM offers and its voices; no voices
// means its voice is typed by name.
type SpeechModel struct {
	Name   string  `json:"name"`
	Voices []Voice `json:"voices"`
}
