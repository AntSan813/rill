package providers

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/AntSan813/rill/internal/domain"
)

var geminiModelID = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

func validGeminiModel(model string) bool { return geminiModelID.MatchString(model) }

type geminiPart struct {
	Text       string `json:"text"`
	Thought    bool   `json:"thought"`
	InlineData *struct {
		MIMEType string `json:"mimeType"`
		Data     string `json:"data"`
	} `json:"inlineData"`
}
type geminiResponse struct {
	PromptFeedback struct {
		BlockReason string `json:"blockReason"`
	} `json:"promptFeedback"`
	Candidates []struct {
		FinishReason string `json:"finishReason"`
		Content      struct {
			Parts []geminiPart `json:"parts"`
		} `json:"content"`
	} `json:"candidates"`
}

func decodeGemini(data []byte) ([]geminiPart, error) {
	var response geminiResponse
	if json.Unmarshal(data, &response) != nil {
		return nil, ErrMalformed
	}
	if response.PromptFeedback.BlockReason != "" {
		return nil, ErrRefusal
	}
	if len(response.Candidates) == 0 {
		return nil, ErrMalformed
	}
	candidate := response.Candidates[0]
	if candidate.FinishReason != "STOP" {
		switch candidate.FinishReason {
		case "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII":
			return nil, ErrRefusal
		case "MAX_TOKENS":
			return nil, &OutputLimitError{}
		default:
			return nil, fmt.Errorf("Gemini did not complete the generation")
		}
	}
	return candidate.Content.Parts, nil
}

type GeminiText struct {
	transport transport
	model     string
}

func (p *GeminiText) Info() Info {
	return p.transport.info("gemini", p.model)
}
func (p *GeminiText) GenerateJSON(ctx context.Context, request JSONRequest) (json.RawMessage, error) {
	ctx = operation(ctx, p.Info(), request.Task)
	if err := ValidateEffort("gemini", p.model, request.Effort); err != nil {
		return nil, err
	}
	input, err := json.Marshal(request.Input)
	if err != nil {
		return nil, err
	}
	outputTokens, ceiling, err := p.transport.outputBudget(request, "gemini", p.model, input)
	if err != nil {
		return nil, err
	}
	payload := map[string]any{
		"systemInstruction": map[string]any{"parts": []map[string]string{{"text": request.Instructions}}},
		"contents":          []map[string]any{{"role": "user", "parts": []map[string]string{{"text": string(input)}}}},
		"generationConfig": map[string]any{
			"maxOutputTokens": outputTokens,
			// The REST enum is APPLICATION_JSON; some guide examples use an
			// SDK MIME string, which the live REST endpoint rejects.
			"responseFormat": map[string]any{"text": map[string]any{"mimeType": "APPLICATION_JSON", "schema": request.Schema}},
		},
	}
	config := payload["generationConfig"].(map[string]any)
	if thinking := geminiThinking(p.model, request.Effort); thinking != nil {
		config["thinkingConfig"] = thinking
	}
	return p.transport.postJSON(ctx, "/models/"+p.model+":generateContent", payload, 2<<20, decodeGeminiJSON, config, "maxOutputTokens", ceiling, request.Validate)
}

func decodeGeminiJSON(data []byte) (json.RawMessage, error) {
	parts, err := decodeGemini(data)
	if err != nil {
		return nil, err
	}
	var output strings.Builder
	for _, part := range parts {
		if !part.Thought {
			output.WriteString(part.Text)
		}
	}
	value := json.RawMessage(output.String())
	if !json.Valid(value) {
		return nil, ErrMalformed
	}
	return value, nil
}

type GeminiSpeech struct {
	transport transport
	model     string
}

func (p *GeminiSpeech) Info() Info {
	return p.transport.info("gemini", p.model)
}
func (p *GeminiSpeech) Synthesize(ctx context.Context, request SpeechRequest) (Audio, error) {
	if strings.TrimSpace(request.Text) == "" || request.Voice == "" {
		return Audio{}, fmt.Errorf("speech needs text and a voice")
	}
	parts := []map[string]any{{"text": request.Text, "speech_metadata": map[string]string{"style": request.Instructions}}}
	return p.synthesize(ctx, parts, geminiVoiceConfig(request.Voice))
}

func geminiVoiceConfig(voice string) map[string]any {
	return map[string]any{"voiceConfig": map[string]any{"prebuiltVoiceConfig": map[string]string{"voiceName": voice}}}
}
func (p *GeminiSpeech) SynthesizeDialogue(ctx context.Context, request DialogueSpeechRequest) (Audio, error) {
	if len(request.Turns) == 0 {
		return Audio{}, fmt.Errorf("speech needs dialogue")
	}
	cast := map[string]domain.Host{}
	for _, host := range request.Hosts {
		if host.ID == "" || host.Voice == "" {
			return Audio{}, fmt.Errorf("speech needs host IDs and voices")
		}
		if _, exists := cast[host.ID]; exists {
			return Audio{}, fmt.Errorf("speech host IDs must be unique")
		}
		cast[host.ID] = host
	}
	used := map[string]bool{}
	parts := []map[string]any{}
	voices := []map[string]any{}
	for _, turn := range request.Turns {
		host, ok := cast[turn.HostID]
		if !ok || strings.TrimSpace(turn.Text) == "" {
			return Audio{}, fmt.Errorf("speech contains an unknown host or empty turn")
		}
		if !used[host.ID] {
			voices = append(voices, map[string]any{"speaker": host.ID, "voiceConfig": map[string]any{"prebuiltVoiceConfig": map[string]string{"voiceName": host.Voice}}})
			used[host.ID] = true
		}
		parts = append(parts, map[string]any{"text": turn.Text, "speech_metadata": map[string]string{"speaker": host.ID, "style": SpeechStyle(host)}})
	}
	if len(used) > 2 {
		return Audio{}, fmt.Errorf("Gemini speech supports at most two speakers per segment")
	}
	if len(used) == 1 {
		host := cast[request.Turns[0].HostID]
		for _, part := range parts {
			delete(part["speech_metadata"].(map[string]string), "speaker")
		}
		return p.synthesize(ctx, parts, geminiVoiceConfig(host.Voice))
	}
	return p.synthesize(ctx, parts, map[string]any{"multiSpeakerVoiceConfig": map[string]any{"speakerVoiceConfigs": voices}})
}
func (p *GeminiSpeech) synthesize(ctx context.Context, parts []map[string]any, speechConfig map[string]any) (Audio, error) {
	ctx = operation(ctx, p.Info(), "")
	payload := map[string]any{
		"contents":         []map[string]any{{"role": "user", "parts": parts}},
		"generationConfig": map[string]any{"responseModalities": []string{"AUDIO"}, "speechConfig": speechConfig},
	}
	data, err := p.transport.post(ctx, "/models/"+p.model+":generateContent", payload, 64<<20)
	if err != nil {
		return Audio{}, err
	}
	output, err := decodeGemini(data)
	if err != nil {
		return Audio{}, err
	}
	for _, part := range output {
		if part.Thought || part.InlineData == nil {
			continue
		}
		mime := strings.ToLower(part.InlineData.MIMEType)
		if mime != "audio/wav" && mime != "audio/x-wav" && mime != "audio_wave" && mime != "audio_wav" {
			return Audio{}, fmt.Errorf("Gemini returned an unsupported audio format")
		}
		raw, err := base64.StdEncoding.DecodeString(part.InlineData.Data)
		if err != nil {
			return Audio{}, ErrMalformed
		}
		return DecodeWAV(raw)
	}
	return Audio{}, ErrMalformed
}

// SpeechStyle is delivery direction, kept separate from the spoken transcript.
func SpeechStyle(host domain.Host) string {
	style := host.Delivery
	if style == "" {
		style = "Warm, conversational radio host. Natural phrasing, varied intonation and relaxed pacing."
		if host.Role == "co-host" {
			style = "Curious, upbeat co-host. Speak like a thoughtful conversation with a friend; use expressive questions and a relaxed pace."
		}
	}
	return style + " Speak only the supplied words, without adding introductions, explanations or sound effects."
}
