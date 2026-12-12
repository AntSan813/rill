package providers

import (
	"errors"
	"sort"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/usage"
)

const (
	DefaultGeminiTextModel   = "gemini-3.5-flash-lite"
	DefaultGeminiSpeechModel = "gemini-3.8-flash-tts"
	DefaultOpenAITextModel   = "gpt-5.6-luna"
	DefaultOpenAISpeechModel = "gpt-4o-mini-tts"
	// A bound on exact historical cache lookups, not an allowance for providers.
	MaxSpeechIdentities = domain.MaxSpeechIdentities
)

var (
	ErrUnsupportedModel  = domain.ErrUnsupportedModel
	ErrModelNotReady     = errors.New("provider configuration is unavailable")
	ErrVoiceIncompatible = errors.New("the selected speech provider does not support this published cast")
)

type ModelSelection = domain.ModelSelection
type ModelSettings = domain.ModelSettings
type ModelState = domain.ModelState

func Selection(info Info) ModelSelection             { return domain.ModelSelectionFromInfo(info) }
func InitialModelState(text, speech Info) ModelState { return domain.InitialModelState(text, speech) }

type ModelChoice struct {
	ModelSelection
	Label               string          `json:"label"`
	Ready               bool            `json:"ready"`
	UnavailableReason   string          `json:"unavailable_reason,omitempty"`
	Info                *Info           `json:"info,omitempty"`
	RateKnown           bool            `json:"rate_known"`
	Rate                *usage.Rate     `json:"rate,omitempty"`
	SuggestedRate       *usage.Rate     `json:"suggested_rate,omitempty"`
	SupportedParameters []string        `json:"supported_parameters,omitempty"`
	OutputModalities    []string        `json:"output_modalities,omitempty"`
	CapabilitiesKnown   bool            `json:"capabilities_known"`
	Reasoning           *ModelReasoning `json:"reasoning,omitempty"`
}

// ModelReasoning preserves the distinction between an omitted effort allowlist
// (no effort selection) and a null allowlist (all gateway efforts accepted).
type ModelReasoning struct {
	SupportedEfforts     []string `json:"supported_efforts"`
	EffortSelectionKnown bool     `json:"effort_selection_known"`
	Mandatory            bool     `json:"mandatory"`
	SupportsMaxTokens    bool     `json:"supports_max_tokens,omitempty"`
	DefaultEffort        string   `json:"default_effort,omitempty"`
	DefaultEnabled       *bool    `json:"default_enabled,omitempty"`
}

type StationVoiceConflict struct {
	StationID           string   `json:"station_id"`
	StationName         string   `json:"station_name"`
	UnsupportedVoiceIDs []string `json:"unsupported_voice_ids"`
}

type VoiceCompatibility struct {
	Compatible           bool                   `json:"compatible"`
	IncompatibleStations []StationVoiceConflict `json:"incompatible_stations"`
}

// CheckVoiceCompatibility is a local, deterministic catalog comparison.
// Disabling speech does not change saved voices and requires no acknowledgement.
func CheckVoiceCompatibility(voices []Voice, enabled bool, channels []domain.Channel) VoiceCompatibility {
	result := VoiceCompatibility{Compatible: true, IncompatibleStations: []StationVoiceConflict{}}
	if !enabled || len(voices) == 0 {
		return result
	}
	allowed := map[string]bool{}
	for _, voice := range voices {
		allowed[voice.ID] = true
	}
	for _, channel := range channels {
		ids := []string{}
		for _, host := range channel.Hosts {
			if !allowed[host.Voice] {
				ids = append(ids, host.Voice)
			}
		}
		ids = domain.Unique(ids)
		if len(ids) != 0 {
			sort.Strings(ids)
			result.Compatible = false
			result.IncompatibleStations = append(result.IncompatibleStations, StationVoiceConflict{channel.ID, channel.Name, ids})
		}
	}
	sort.Slice(result.IncompatibleStations, func(i, j int) bool {
		return result.IncompatibleStations[i].StationID < result.IncompatibleStations[j].StationID
	})
	return result
}

func ValidateVoices(speech SpeechProvider, hosts []domain.Host) error {
	if speech == nil || speech.Info().Mode != "generated" {
		return nil
	}
	check := CheckVoiceCompatibility(Voices(speech), true, []domain.Channel{{Hosts: hosts}})
	if !check.Compatible {
		return ErrVoiceIncompatible
	}
	return nil
}

func modelLabel(selection ModelSelection) string {
	if selection.Provider == "preview" {
		return "Source excerpt preview"
	}
	if selection.Provider == "none" {
		return "Speech disabled"
	}
	return providerLabel(selection.Provider) + " · " + selection.Model
}

func providerLabel(provider string) string {
	label := map[string]string{"preview": "Source excerpt preview", "gemini": "Gemini", "openai": "OpenAI", "openai-compatible": "Compatible endpoint", "anthropic": "Anthropic"}[provider]
	if label == "" {
		return provider
	}
	return label
}

func validModelSelection(selection ModelSelection, text bool) bool {
	return domain.ValidModelSelection(selection, text)
}
func validIdentity(info Info, text bool) bool { return domain.ValidModelIdentity(info, text) }
func ValidateSpeechIdentity(info Info) error  { return domain.ValidateSpeechIdentity(info) }
