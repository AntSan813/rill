package providers

type Voice struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// VoiceProvider is optional so speech adapters can supply their own UI catalog.
type VoiceProvider interface{ Voices() []Voice }

func Voices(speech SpeechProvider) []Voice {
	if catalog, ok := speech.(VoiceProvider); ok {
		return catalog.Voices()
	}
	return []Voice{}
}

// Google's featured prebuilt studio voices; no network or credentials needed.
// https://ai.google.dev/gemini-api/docs/generate-content/speech-generation
func (*GeminiSpeech) Voices() []Voice {
	return []Voice{
		{"Sulafat", "Sulafat", "Warm"}, {"Puck", "Puck", "Upbeat"},
		{"Zephyr", "Zephyr", "Bright"}, {"Charon", "Charon", "Informative"},
		{"Kore", "Kore", "Firm"}, {"Fenrir", "Fenrir", "Excitable"},
		{"Leda", "Leda", "Youthful"}, {"Orus", "Orus", "Firm"},
		{"Aoede", "Aoede", "Breezy"}, {"Callirrhoe", "Callirrhoe", "Easy-going"},
		{"Autonoe", "Autonoe", "Bright"}, {"Enceladus", "Enceladus", "Breathy"},
		{"Iapetus", "Iapetus", "Clear"}, {"Umbriel", "Umbriel", "Easy-going"},
		{"Algieba", "Algieba", "Smooth"}, {"Despina", "Despina", "Smooth"},
		{"Erinome", "Erinome", "Clear"}, {"Algenib", "Algenib", "Gravelly"},
		{"Rasalgethi", "Rasalgethi", "Informative"}, {"Laomedeia", "Laomedeia", "Upbeat"},
		{"Achernar", "Achernar", "Soft"}, {"Alnilam", "Alnilam", "Firm"},
		{"Schedar", "Schedar", "Even"}, {"Gacrux", "Gacrux", "Mature"},
		{"Pulcherrima", "Pulcherrima", "Forward"}, {"Achird", "Achird", "Friendly"},
		{"Zubenelgenubi", "Zubenelgenubi", "Casual"}, {"Vindemiatrix", "Vindemiatrix", "Gentle"},
		{"Sadachbia", "Sadachbia", "Lively"}, {"Sadaltager", "Sadaltager", "Knowledgeable"},
	}
}

func (p *OpenAISpeech) Voices() []Voice {
	ids := []string{"marin", "cedar", "alloy", "ash", "ballad", "coral", "echo", "fable", "nova", "onyx", "sage", "shimmer", "verse"}
	if p.model == "tts-1" || p.model == "tts-1-hd" {
		ids = []string{"alloy", "ash", "coral", "echo", "fable", "nova", "onyx", "sage", "shimmer"}
	}
	result := make([]Voice, 0, len(ids))
	for _, id := range ids {
		result = append(result, Voice{ID: id, Name: id})
	}
	return result
}
