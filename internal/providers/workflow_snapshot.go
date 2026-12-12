package providers

import (
	"context"
	"errors"

	"github.com/AntSan813/rill/internal/domain"
)

var ErrWorkflowConfiguration = errors.New("the saved workflow provider configuration is unavailable")

// WorkflowModels contains reconstructable non-secret configuration. Adapters
// and credentials never enter workflow records or Temporal arguments.
type WorkflowModels struct {
	Text           ModelSelection                             `json:"text"`
	Speech         ModelSelection                             `json:"speech"`
	Roles          map[domain.AIRole]domain.RoleModelSettings `json:"roles"`
	Identities     map[domain.AIRole]Info                     `json:"identities"`
	SpeechInfo     Info                                       `json:"speech_info"`
	SpeechRetries  *domain.RetryOverrides                     `json:"speech_retries,omitempty"`
	Attempts       map[domain.AIRole]int                      `json:"attempts"`
	SpeechAttempts int                                        `json:"speech_attempts"`
}

func DescribeWorkflowModels(pair Snapshot) WorkflowModels {
	result := WorkflowModels{Roles: map[domain.AIRole]domain.RoleModelSettings{}, Identities: map[domain.AIRole]Info{}, Attempts: map[domain.AIRole]int{}, SpeechAttempts: 3, SpeechRetries: pair.SpeechRetries}
	if pair.Text != nil {
		info := pair.Text.Info()
		result.Text = ModelSelection{Provider: info.Name, Model: info.Model}
	}
	if pair.Speech != nil {
		result.SpeechInfo = pair.Speech.Info()
		result.Speech = ModelSelection{Provider: result.SpeechInfo.Name, Model: result.SpeechInfo.Model}
	}
	for _, role := range domain.TextRoles() {
		provider := pair.TextProviderFor(role)
		if provider == nil {
			continue
		}
		info := provider.Info()
		selection := ModelSelection{Provider: info.Name, Model: info.Model}
		result.Roles[role] = domain.RoleModelSettings{Model: &selection, AdditionalInstructions: pair.AdditionalInstructions[role], Effort: pair.Efforts[role], Retries: pair.Retries[role]}
		result.Identities[role] = info
		result.Attempts[role] = 3
		if retry := pair.Retries[role]; retry != nil && retry.MaxAttempts != nil {
			result.Attempts[role] = *retry.MaxAttempts
		}
	}
	if pair.SpeechRetries != nil && pair.SpeechRetries.MaxAttempts != nil {
		result.SpeechAttempts = *pair.SpeechRetries.MaxAttempts
	}
	return result
}

func (r *Runtime) DescribeWorkflowModels(pair Snapshot) WorkflowModels {
	result := DescribeWorkflowModels(pair)
	r.buildMu.Lock()
	defer r.buildMu.Unlock()
	for _, role := range domain.TextRoles() {
		if pair.Retries[role] != nil && pair.Retries[role].MaxAttempts != nil {
			continue
		}
		if effective, ok := definition(r.config, result.Identities[role].Name); ok {
			result.Attempts[role] = max(1, effective.Limits.MaxAttempts)
		}
	}
	if pair.SpeechRetries == nil || pair.SpeechRetries.MaxAttempts == nil {
		if effective, ok := definition(r.config, result.SpeechInfo.Name); ok {
			result.SpeechAttempts = max(1, effective.Limits.MaxAttempts)
		}
	}
	return result
}

func (saved WorkflowModels) Matches(pair Snapshot) bool {
	current := DescribeWorkflowModels(pair)
	return domain.JSONHash(current.Identities) == domain.JSONHash(saved.Identities) &&
		current.SpeechInfo == saved.SpeechInfo && domain.JSONHash(current.Roles) == domain.JSONHash(saved.Roles) &&
		domain.JSONHash(current.SpeechRetries) == domain.JSONHash(saved.SpeechRetries)
}

func (r *Runtime) RestoreWorkflowModels(saved WorkflowModels) (Snapshot, error) {
	// A provider edit can change default attempts between activities. Resolve
	// inherited limits from the frozen receipt while constructing adapters;
	// retain nil overrides in metadata because they describe the original job.
	roles := make(map[domain.AIRole]domain.RoleModelSettings, len(saved.Roles))
	for role, settings := range saved.Roles {
		retry, err := workflowRetryAttempts(settings.Retries, saved.Attempts[role])
		if err != nil {
			return Snapshot{}, ErrWorkflowConfiguration
		}
		settings.Retries = retry
		roles[role] = settings
	}
	speechRetries, err := workflowRetryAttempts(saved.SpeechRetries, saved.SpeechAttempts)
	if err != nil {
		return Snapshot{}, ErrWorkflowConfiguration
	}
	pair, err := r.PrepareRoleSettings(saved.Text, saved.Speech, roles, speechRetries)
	if err != nil {
		return Snapshot{}, ErrWorkflowConfiguration
	}
	for role, settings := range saved.Roles {
		pair.Retries[role], err = domain.NormalizeRetryOverrides(settings.Retries)
		if err != nil {
			return Snapshot{}, ErrWorkflowConfiguration
		}
	}
	pair.SpeechRetries, err = domain.NormalizeRetryOverrides(saved.SpeechRetries)
	if err != nil || !saved.Matches(pair) {
		return Snapshot{}, ErrWorkflowConfiguration
	}
	return pair, nil
}

func workflowRetryAttempts(original *domain.RetryOverrides, attempts int) (*domain.RetryOverrides, error) {
	retry, err := domain.NormalizeRetryOverrides(original)
	if err != nil {
		return nil, err
	}
	if retry == nil {
		retry = &domain.RetryOverrides{}
	}
	if retry.MaxAttempts == nil {
		retry.MaxAttempts = &attempts
	}
	return domain.NormalizeRetryOverrides(retry)
}

func WithSnapshot(ctx context.Context, pair Snapshot) context.Context {
	return context.WithValue(ctx, modelSnapshotKey{}, pair)
}
