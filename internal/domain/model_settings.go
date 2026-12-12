package domain

import (
	"errors"
	"regexp"
	"time"
	"unicode/utf8"
)

// ProviderInfo is a safe cache identity. Namespace is a one-way endpoint hash;
// provider credentials and endpoint URLs are never part of persisted settings.
type ProviderInfo struct {
	Name      string `json:"name"`
	Model     string `json:"model"`
	Mode      string `json:"mode"`
	Namespace string `json:"namespace,omitempty"`
}

func (info ProviderInfo) Fingerprint() string { return JSONHash(info) }

const MaxSpeechIdentities = 64

var ErrUnsupportedModel = errors.New("model is not in the supported catalog")
var ErrModelHistoryFull = errors.New("historical provider identity limit reached")
var modelID = regexp.MustCompile(`^~?[A-Za-z0-9][A-Za-z0-9_./:-]*$`)
var identityNamespace = regexp.MustCompile(`^[a-f0-9]{24}$`)
var providerID = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

func ValidProviderID(id string) bool {
	return len(id) <= 80 && providerID.MatchString(id) && id != "preview" && id != "none" && id != "auto"
}

type ModelSelection struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

type AIRole string

const (
	RoleWriter                AIRole = "writer"
	RoleReviewer              AIRole = "reviewer"
	RoleGrouping              AIRole = "grouping"
	RoleSegue                 AIRole = "segue"
	RoleAssistant             AIRole = "assistant"
	RoleMatcher               AIRole = "matcher"
	RoleJudge                 AIRole = "judge"
	MaxAdditionalInstructions        = 2000
)

func TextRoles() []AIRole {
	return []AIRole{RoleWriter, RoleReviewer, RoleGrouping, RoleSegue, RoleAssistant, RoleMatcher, RoleJudge}
}

type RoleModelSettings struct {
	Model                  *ModelSelection `json:"model,omitempty"`
	Effort                 string          `json:"effort,omitempty"`
	AdditionalInstructions string          `json:"additional_instructions"`
	Retries                *RetryOverrides `json:"retries,omitempty"`
}

var ErrInvalidModelInstructions = errors.New("invalid AI role or additional instructions")
var ErrInvalidModelRetries = errors.New("invalid operation retries")
var ErrInvalidModelEffort = errors.New("use default, none, low, medium or high thinking effort")

type RetryOverrides struct {
	MaxAttempts           *int `json:"max_attempts,omitempty"`
	RequestTimeoutSeconds *int `json:"request_timeout_seconds,omitempty"`
}

func NormalizeRetryOverrides(value *RetryOverrides) (*RetryOverrides, error) {
	if value == nil || value.MaxAttempts == nil && value.RequestTimeoutSeconds == nil {
		return nil, nil
	}
	copy := &RetryOverrides{}
	if value.MaxAttempts != nil {
		if *value.MaxAttempts < 1 || *value.MaxAttempts > 10 {
			return nil, ErrInvalidModelRetries
		}
		attempts := *value.MaxAttempts
		copy.MaxAttempts = &attempts
	}
	if value.RequestTimeoutSeconds != nil {
		if *value.RequestTimeoutSeconds < 1 || *value.RequestTimeoutSeconds > 600 {
			return nil, ErrInvalidModelRetries
		}
		timeout := *value.RequestTimeoutSeconds
		copy.RequestTimeoutSeconds = &timeout
	}
	return copy, nil
}

// NormalizeModelRoles also preserves legacy no-op saves: empty roles add no
// stored fields, and a missing role model continues to follow the default.
func NormalizeModelRoles(roles map[AIRole]RoleModelSettings) (map[AIRole]RoleModelSettings, error) {
	var result map[AIRole]RoleModelSettings
	for role, value := range roles {
		known := false
		for _, allowed := range TextRoles() {
			known = known || role == allowed
		}
		if !known || !utf8.ValidString(value.AdditionalInstructions) || utf8.RuneCountInString(value.AdditionalInstructions) > MaxAdditionalInstructions {
			return nil, ErrInvalidModelInstructions
		}
		if value.Model != nil {
			if !ValidModelSelection(*value.Model, true) {
				return nil, ErrUnsupportedModel
			}
			copy := *value.Model
			value.Model = &copy
		}
		switch value.Effort {
		case "", "default":
			value.Effort = ""
		case "none", "low", "medium", "high":
		default:
			return nil, ErrInvalidModelEffort
		}
		var err error
		value.Retries, err = NormalizeRetryOverrides(value.Retries)
		if err != nil {
			return nil, err
		}
		if value.Model == nil && value.AdditionalInstructions == "" && value.Retries == nil && value.Effort == "" {
			continue
		}
		if result == nil {
			result = map[AIRole]RoleModelSettings{}
		}
		result[role] = value
	}
	return result, nil
}

func ModelSelectionFromInfo(info ProviderInfo) ModelSelection {
	model := info.Model
	if info.Mode != "generated" {
		model = ""
	}
	return ModelSelection{Provider: info.Name, Model: model}
}

type ModelSettings struct {
	Revision      int64                        `json:"revision"`
	Text          ModelSelection               `json:"text"`
	Speech        ModelSelection               `json:"speech"`
	Roles         map[AIRole]RoleModelSettings `json:"roles,omitempty"`
	SpeechRetries *RetryOverrides              `json:"speech_retries,omitempty"`
	UpdatedAt     time.Time                    `json:"updated_at"`
}

type ModelState struct {
	Text             ModelSelection               `json:"text"`
	Speech           ModelSelection               `json:"speech"`
	Roles            map[AIRole]RoleModelSettings `json:"roles,omitempty"`
	SpeechRetries    *RetryOverrides              `json:"speech_retries,omitempty"`
	SchedulingText   ProviderInfo                 `json:"scheduling_text"`
	SpeechIdentities []ProviderInfo               `json:"speech_identities"`
}

func InitialModelState(text, speech ProviderInfo) ModelState {
	return ModelState{Text: ModelSelectionFromInfo(text), Speech: ModelSelectionFromInfo(speech), SchedulingText: text, SpeechIdentities: []ProviderInfo{speech}}
}

func (state ModelState) WithSelections(text, speech ModelSelection, identity ProviderInfo) (ModelState, error) {
	if !ValidModelSelection(text, true) || !ValidModelSelection(speech, false) || ValidateSpeechIdentity(identity) != nil || ModelSelectionFromInfo(identity) != speech {
		return state, ErrUnsupportedModel
	}
	state.Text, state.Speech = text, speech
	state.SpeechIdentities = append([]ProviderInfo(nil), state.SpeechIdentities...)
	for _, existing := range state.SpeechIdentities {
		if existing == identity {
			return state, nil
		}
	}
	if len(state.SpeechIdentities) >= MaxSpeechIdentities {
		return state, ErrModelHistoryFull
	}
	state.SpeechIdentities = append(state.SpeechIdentities, identity)
	return state, nil
}

func ValidModelSelection(selection ModelSelection, text bool) bool {
	if text && selection.Provider == "preview" || !text && selection.Provider == "none" {
		return selection.Model == ""
	}
	if selection.Model == "" || len(selection.Model) > 200 || !modelID.MatchString(selection.Model) {
		return false
	}
	return ValidProviderID(selection.Provider)
}

func ValidModelIdentity(info ProviderInfo, text bool) bool {
	if info.Namespace != "" && !identityNamespace.MatchString(info.Namespace) {
		return false
	}
	if text && info.Name == "preview" {
		return info.Mode == "preview" && info.Namespace == "" && len(info.Model) <= 200 && (info.Model == "" || modelID.MatchString(info.Model))
	}
	if !text && info.Name == "none" {
		return info.Mode == "unavailable" && info.Model == "" && info.Namespace == ""
	}
	return info.Mode == "generated" && ValidModelSelection(ModelSelectionFromInfo(info), text)
}

func ValidateSpeechIdentity(info ProviderInfo) error {
	if !ValidModelIdentity(info, false) {
		return ErrUnsupportedModel
	}
	return nil
}
