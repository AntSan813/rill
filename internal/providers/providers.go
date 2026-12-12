// Package providers owns vendor transport. Editorial code depends only on these interfaces.
package providers

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/AntSan813/rill/internal/domain"
	"fmt"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

var ErrUnavailable = errors.New("provider unavailable")

// A Rejection names refused generated output with fixed text, so request logs
// can record why without echoing provider bodies, prompts or secrets.
type Rejection string

func (r Rejection) Error() string { return string(r) }

const (
	ErrRefusal    Rejection = "provider declined the request"
	ErrMalformed  Rejection = "provider returned malformed structured output"
	ErrIncomplete Rejection = "provider stopped before finishing, usually at the output token limit"
)

type Info = domain.ProviderInfo

type JSONRequest struct {
	Task         string
	Instructions string
	Input        any
	Schema       json.RawMessage
	// Effort is the pinned operation setting. Empty/default preserve Rill's
	// historical adapter defaults (Gemini LOW); explicit values are validated.
	Effort string `json:",omitempty"`
	// Visible JSON output allocation, excluding thinking. Zero derives a task
	// allocation; the adapter adds thinking headroom to the transport limit.
	MaxOutputTokens int
	// Validate optionally checks decoded JSON inside the transport's existing
	// attempt loop, allowing up to MalformedJSONRetries for malformed answers.
	// It is local behavior, never part of a serialized request or provider payload.
	Validate func(json.RawMessage) error `json:"-"`
}
type TextProvider interface {
	Info() Info
	GenerateJSON(context.Context, JSONRequest) (json.RawMessage, error)
}
type Audio struct {
	PCM        []byte
	SampleRate int
	Channels   int
}
type SpeechRequest struct {
	Text         string
	Voice        string
	Instructions string
}
type SpeechProvider interface {
	Info() Info
	Synthesize(context.Context, SpeechRequest) (Audio, error)
}

// DialogueSpeechProvider lets vendors preserve timing across a conversation.
// Providers without this optional capability continue to render individual turns.
type DialogueSpeechRequest struct {
	Turns []domain.Turn
	Hosts []domain.Host
}
type DialogueSpeechProvider interface {
	SynthesizeDialogue(context.Context, DialogueSpeechRequest) (Audio, error)
}
type MemoryQuery struct {
	Story domain.Story
	At    time.Time
	Limit int
	// A nonnil corpus is already scoped by the station's source/topic rules.
	// Memory providers rank this corpus rather than acquiring global evidence.
	Corpus []domain.Story
}
type MemoryProvider interface {
	Recall(context.Context, MemoryQuery) ([]domain.Memory, error)
}

type Config struct {
	TextProvider                    string
	SpeechProvider                  string
	TextModel                       string
	SpeechModel                     string
	OpenAIKey                       string
	OpenAIBaseURL                   string
	CompatibleKey                   string
	CompatibleBaseURL               string
	AllowPrivateCompatibleEndpoints bool
	GeminiKey                       string
	GeminiBaseURL                   string
	GeminiVoiceSpacing              string
	ProviderDefinitions             map[string]ProviderDefinition
	disabledProviders               map[string]bool
	savedEndpoints                  map[string]bool
	providerKeys                    map[string]string
	modelMetadata                   func(string, ModelSelection) (discoveredModel, bool)
	AnthropicKey                    string
	AnthropicBaseURL                string
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
func ConfigFromEnv() Config {
	config := Config{
		TextProvider: env("FINALFM_TEXT_PROVIDER", "auto"), SpeechProvider: env("FINALFM_SPEECH_PROVIDER", "auto"),
		TextModel: os.Getenv("FINALFM_TEXT_MODEL"), SpeechModel: os.Getenv("FINALFM_SPEECH_MODEL"),
		OpenAIKey: os.Getenv("OPENAI_API_KEY"), OpenAIBaseURL: env("OPENAI_BASE_URL", "https://api.openai.com/v1"),
		CompatibleKey: os.Getenv("FINALFM_COMPATIBLE_API_KEY"), CompatibleBaseURL: os.Getenv("FINALFM_COMPATIBLE_BASE_URL"),
		AllowPrivateCompatibleEndpoints: os.Getenv("FINALFM_ALLOW_PRIVATE_COMPATIBLE_ENDPOINTS") == "true",
		GeminiKey:                       env("GOOGLE_API_KEY", os.Getenv("GEMINI_API_KEY")), GeminiBaseURL: env("GEMINI_BASE_URL", "https://generativelanguage.googleapis.com/v1beta"),
		GeminiVoiceSpacing: os.Getenv("FINALFM_GEMINI_VOICE_SPACING"),
		AnthropicKey:       os.Getenv("ANTHROPIC_API_KEY"), AnthropicBaseURL: env("ANTHROPIC_BASE_URL", "https://api.anthropic.com/v1"),
	}
	config.providerKeys = map[string]string{}
	for _, variable := range os.Environ() {
		name, value, _ := strings.Cut(variable, "=")
		if strings.HasPrefix(name, "FINALFM_PROVIDER_KEY_") {
			config.providerKeys[name] = value
		}
	}
	return config
}

type TextFactory func(Config, *http.Client) (TextProvider, error)
type SpeechFactory func(Config, *http.Client) (SpeechProvider, error)
type Registry struct {
	text              map[string]TextFactory
	speech            map[string]SpeechFactory
	providerTransport func(Config, string, *http.Client) (transport, error)
	setPacingRate     func(Config)
}

func NewRegistry() *Registry {
	var pacingMu sync.Mutex
	pacing := map[string]*requestPacer{}
	pacer := func(provider, base, key, rpm string) *requestPacer {
		identity := domain.Hash(provider, strings.TrimRight(base, "/"), key)
		pacingMu.Lock()
		defer pacingMu.Unlock()
		if p := pacing[identity]; p != nil {
			return p
		}
		spacing, _ := requestSpacing(rpm)
		p := newRequestPacer(spacing)
		pacing[identity] = p
		return p
	}
	r := &Registry{text: map[string]TextFactory{}, speech: map[string]SpeechFactory{}}
	r.RegisterText("preview", func(_ Config, _ *http.Client) (TextProvider, error) { return Preview{}, nil })
	r.RegisterSpeech("none", func(_ Config, _ *http.Client) (SpeechProvider, error) { return DisabledSpeech{}, nil })
	r.providerTransport = func(c Config, id string, client *http.Client) (transport, error) {
		value, ok := definition(c, id)
		if !ok {
			return transport{}, fmt.Errorf("unknown provider %q", id)
		}
		key := providerKey(c, id)
		if err := missingProviderKey(c, id); err != nil {
			return transport{}, err
		}
		if !validProviderEndpoint(value.BaseURL) {
			return transport{}, ErrModelNotReady
		}
		client, err := providerClient(c, id, client)
		if err != nil {
			return transport{}, err
		}
		attempts, retryWait := transportLimits(value.Limits)
		header := ""
		if value.APIType == "gemini" {
			header = "x-goog-api-key"
		}
		if value.APIType == "anthropic" {
			header = "x-api-key"
		}
		t := transport{base: value.BaseURL, key: key, keyHeader: header, client: client, maxAttempts: attempts, maxRetryWait: retryWait, pacer: pacer(id, value.BaseURL, key, requestRate(value.Limits)), providerName: id, apiType: value.APIType, requestOptions: value.RequestOptions}
		if c.modelMetadata != nil {
			identity := catalogIdentity(c, id)
			t.modelMetadata = func(model string) (discoveredModel, bool) {
				return c.modelMetadata(identity, ModelSelection{Provider: id, Model: model})
			}
		}
		return t, nil
	}

	r.setPacingRate = func(c Config) {
		pacingMu.Lock()
		defer pacingMu.Unlock()
		for _, id := range providerIDs(c) {
			value, _ := definition(c, id)
			identity := domain.Hash(id, strings.TrimRight(value.BaseURL, "/"), providerKey(c, id))
			if p := pacing[identity]; p != nil {
				minimum, _ := requestSpacing(requestRate(value.Limits))
				p.mu.Lock()
				if p.spacing == p.minimum {
					p.spacing = minimum
				} else {
					p.spacing = max(p.spacing, minimum)
				}
				p.minimum = minimum
				p.notify()
				p.mu.Unlock()
			}
		}
	}
	return r
}
func (r *Registry) RegisterText(name string, factory TextFactory)     { r.text[name] = factory }
func (r *Registry) RegisterSpeech(name string, factory SpeechFactory) { r.speech[name] = factory }

// ResolveConfig applies provider selection and adapter defaults without I/O.
func ResolveConfig(c Config) (Config, error) {
	if c.TextProvider == "auto" || c.TextProvider == "" {
		c.TextProvider = "preview"
		if providerKey(c, "openai") != "" && !c.disabledProviders["openai"] {
			c.TextProvider = "openai"
		}
		if providerKey(c, "gemini") != "" && !c.disabledProviders["gemini"] {
			c.TextProvider = "gemini"
		}
	}
	if c.SpeechProvider == "auto" || c.SpeechProvider == "" {
		c.SpeechProvider = "none"
		if providerKey(c, "openai") != "" && !c.disabledProviders["openai"] {
			c.SpeechProvider = "openai"
		}
		if providerKey(c, "gemini") != "" && !c.disabledProviders["gemini"] {
			c.SpeechProvider = "gemini"
		}
	}
	if c.OpenAIBaseURL == "" {
		c.OpenAIBaseURL = "https://api.openai.com/v1"
	}
	if c.GeminiBaseURL == "" {
		c.GeminiBaseURL = "https://generativelanguage.googleapis.com/v1beta"
	}
	if c.AnthropicBaseURL == "" {
		c.AnthropicBaseURL = "https://api.anthropic.com/v1"
	}
	if c.TextModel == "" {
		switch providerAPIType(c, c.TextProvider) {
		case "gemini":
			c.TextModel = DefaultGeminiTextModel
		case "openai":
			c.TextModel = DefaultOpenAITextModel
		case "anthropic":
			c.TextModel = DefaultAnthropicTextModel
		case "openai-compatible":
			return c, fmt.Errorf("FINALFM_TEXT_MODEL is required for an OpenAI-compatible endpoint")
		}
	}
	if c.SpeechModel == "" {
		switch providerAPIType(c, c.SpeechProvider) {
		case "gemini":
			c.SpeechModel = DefaultGeminiSpeechModel
		case "openai":
			c.SpeechModel = DefaultOpenAISpeechModel
		}
	}
	return c, nil
}

func (r *Registry) Build(c Config, client *http.Client) (TextProvider, SpeechProvider, error) {
	if client == nil {
		client = &http.Client{Timeout: 180 * time.Second}
	}
	var err error
	c, err = ResolveConfig(c)
	if err != nil {
		return nil, nil, err
	}
	text, err := r.buildText(c, client)
	if err != nil {
		return nil, nil, err
	}
	speech, err := r.buildSpeech(c, client)
	return text, speech, err

}

type DisabledSpeech struct{}

func (DisabledSpeech) Info() Info { return Info{Name: "none", Mode: "unavailable"} }
func (DisabledSpeech) Synthesize(context.Context, SpeechRequest) (Audio, error) {
	return Audio{}, ErrUnavailable
}

func requestSpacing(value string) (time.Duration, error) {
	if value == "" {
		return 0, nil
	}
	rpm, err := strconv.ParseFloat(value, 64)
	if err != nil || math.IsNaN(rpm) || math.IsInf(rpm, 0) || rpm < 0 || rpm > 60000 || rpm > 0 && rpm < .01 {
		return 0, fmt.Errorf("invalid request rate")
	}
	if rpm == 0 {
		return 0, nil
	}
	return time.Duration(math.Ceil(float64(time.Minute) / rpm)), nil
}

func (r *Registry) buildText(c Config, client *http.Client) (TextProvider, error) {
	if factory, ok := r.text[c.TextProvider]; ok {
		return factory(c, client)
	}
	t, err := r.providerTransport(c, c.TextProvider, client)
	if err != nil {
		return nil, err
	}
	switch providerAPIType(c, c.TextProvider) {
	case "gemini":
		if !validGeminiModel(c.TextModel) || !strings.HasPrefix(c.TextModel, "gemini-") {
			return nil, ErrUnsupportedModel
		}
		return &GeminiText{transport: t, model: c.TextModel}, nil
	case "anthropic":
		return &AnthropicText{transport: t, model: c.TextModel}, nil
	case "openai":
		return &OpenAIText{transport: t, model: c.TextModel}, nil
	case "openai-compatible":
		return &CompatibleText{transport: t, model: c.TextModel}, nil
	}
	return nil, ErrUnsupportedModel
}
func (r *Registry) buildSpeech(c Config, client *http.Client) (SpeechProvider, error) {
	if factory, ok := r.speech[c.SpeechProvider]; ok {
		return factory(c, client)
	}
	t, err := r.providerTransport(c, c.SpeechProvider, client)
	if err != nil {
		return nil, err
	}
	switch providerAPIType(c, c.SpeechProvider) {
	case "gemini":
		if !validGeminiModel(c.SpeechModel) || !strings.HasPrefix(c.SpeechModel, "gemini-") || !strings.Contains(c.SpeechModel, "tts") {
			return nil, ErrUnsupportedModel
		}
		return &GeminiSpeech{transport: t, model: c.SpeechModel}, nil
	case "openai":
		return &OpenAISpeech{transport: t, model: c.SpeechModel}, nil
	}
	return nil, ErrUnsupportedModel
}
