package providers

import (
	"context"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

type operationPolicy struct {
	maxAttempts    int
	requestTimeout time.Duration
}

type operationPolicyKey struct{}

func policyFor(value *domain.RetryOverrides) operationPolicy {
	policy := operationPolicy{}
	if value != nil {
		if value.MaxAttempts != nil {
			policy.maxAttempts = *value.MaxAttempts
		}
		if value.RequestTimeoutSeconds != nil {
			policy.requestTimeout = time.Duration(*value.RequestTimeoutSeconds) * time.Second
		}
	}
	return policy
}

func (p operationPolicy) context(ctx context.Context) context.Context {
	if p == (operationPolicy{}) {
		return ctx
	}
	return context.WithValue(ctx, operationPolicyKey{}, p)
}

func (t transport) forOperation(ctx context.Context) transport {
	policy, _ := ctx.Value(operationPolicyKey{}).(operationPolicy)
	if policy.maxAttempts > 0 {
		t.maxAttempts = policy.maxAttempts
	}
	if policy.requestTimeout > 0 {
		t.requestTimeout = policy.requestTimeout
	}
	return t
}

type retrySpeech struct {
	SpeechProvider
	policy operationPolicy
}

func (p retrySpeech) Synthesize(ctx context.Context, request SpeechRequest) (Audio, error) {
	return p.SpeechProvider.Synthesize(p.policy.context(ctx), request)
}

func (p retrySpeech) Voices() []Voice { return Voices(p.SpeechProvider) }

type retryDialogueSpeech struct {
	retrySpeech
	dialogue DialogueSpeechProvider
}

func (p retryDialogueSpeech) SynthesizeDialogue(ctx context.Context, request DialogueSpeechRequest) (Audio, error) {
	return p.dialogue.SynthesizeDialogue(p.policy.context(ctx), request)
}

func withSpeechRetries(provider SpeechProvider, retries *domain.RetryOverrides) SpeechProvider {
	policy := policyFor(retries)
	if policy == (operationPolicy{}) {
		return provider
	}
	wrapped := retrySpeech{SpeechProvider: provider, policy: policy}
	if dialogue, ok := provider.(DialogueSpeechProvider); ok {
		return retryDialogueSpeech{retrySpeech: wrapped, dialogue: dialogue}
	}
	return wrapped
}
