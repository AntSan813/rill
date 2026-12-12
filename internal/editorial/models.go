package editorial

import (
	"context"
	"fmt"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

func (p *Producer) PinModels(ctx context.Context) context.Context {
	if p.Models != nil {
		return p.Models.Pin(ctx)
	}
	return ctx
}

func (p *Producer) TextProvider(ctx context.Context) providers.TextProvider {
	return p.TextProviderFor(ctx, domain.RoleWriter)
}

func (p *Producer) TextProviderFor(ctx context.Context, role domain.AIRole) providers.TextProvider {
	if pair, ok := providers.SnapshotFromContext(ctx); ok && pair.Text != nil {
		return pair.TextProviderFor(role)
	}
	if p.Models != nil {
		return p.Models.Current().TextProviderFor(role)
	}
	return p.Text
}

func (p *Producer) MatcherProvider(ctx context.Context) providers.TextProvider {
	return p.TextProviderFor(ctx, domain.RoleMatcher)
}

func (p *Producer) JudgeProvider(ctx context.Context) providers.TextProvider {
	return p.TextProviderFor(ctx, domain.RoleJudge)
}

func (p *Producer) AdditionalInstructions(ctx context.Context, role domain.AIRole) string {
	if pair, ok := providers.SnapshotFromContext(ctx); ok {
		return pair.AdditionalInstructions[role]
	}
	if p.Models != nil {
		return p.Models.Current().AdditionalInstructions[role]
	}
	return ""
}

func (p *Producer) RoleInstructionFingerprint(ctx context.Context, role domain.AIRole) string {
	return domain.Hash(string(role), p.AdditionalInstructions(ctx, role))
}

func (p *Producer) roleEffort(ctx context.Context, role domain.AIRole) string {
	var effort string
	if pair, ok := providers.SnapshotFromContext(ctx); ok {
		effort = pair.Efforts[role]
	} else if p.Models != nil {
		effort = p.Models.Current().Efforts[role]
	}
	// Both forms leave the provider default unchanged and retain historical
	// cache identities created before explicit effort controls existed.
	if effort == "default" {
		return ""
	}
	return effort
}

func (p *Producer) RoleFingerprint(ctx context.Context, role domain.AIRole) string {
	info := providers.Info{Name: "none", Mode: "unavailable"}
	if provider := p.TextProviderFor(ctx, role); provider != nil {
		info = provider.Info()
	}
	return domain.Hash(info.Fingerprint(), p.roleSettingsFingerprint(ctx, role))
}

func (p *Producer) roleSettingsFingerprint(ctx context.Context, role domain.AIRole) string {
	key := p.RoleInstructionFingerprint(ctx, role)
	if effort := p.roleEffort(ctx, role); effort != "" {
		key = domain.Hash(key, "thinking-effort-v1", effort)
	}
	return key
}

// RoleSettingsFingerprint identifies instructions and effort independently of
// the provider, for caches that already include their provider identity.
func (p *Producer) RoleSettingsFingerprint(ctx context.Context, role domain.AIRole) string {
	return p.roleSettingsFingerprint(ctx, role)
}

func (p *Producer) schedulingText() providers.Info {
	if p.Models != nil {
		return p.Models.SchedulingText()
	}
	if p.Text != nil {
		return p.Text.Info()
	}
	return providers.Info{Name: "none", Mode: "unavailable"}
}

func (p *Producer) dialogueFingerprint(channel domain.Channel) string {
	return p.dialogueFingerprintContext(context.Background(), channel)
}

func (p *Producer) dialogueFingerprintContext(ctx context.Context, channel domain.Channel) string {
	writer := p.TextProviderFor(ctx, domain.RoleWriter).Info()
	key := p.lengthFingerprint(ctx, dialogueFingerprint(channel, writer))
	key = p.dialogueInstructionsFingerprint(ctx, key)
	if reviewer := p.TextProviderFor(ctx, domain.RoleReviewer); reviewer != nil && reviewer.Info() != writer {
		key = domain.Hash(key, "reviewer-model-v1", reviewer.Info().Fingerprint())
	}
	return key
}

func (p *Producer) dialogueInstructionsFingerprint(ctx context.Context, key string) string {
	for _, role := range []domain.AIRole{domain.RoleWriter, domain.RoleReviewer} {
		if additional := p.AdditionalInstructions(ctx, role); additional != "" {
			key = domain.Hash(key, string(role), additional)
		}
		if effort := p.roleEffort(ctx, role); effort != "" {
			key = domain.Hash(key, string(role), "thinking-effort-v1", effort)
		}
	}
	return key
}

// Shared queues apply real cast/cap edits to new publications. Only the text
// adapter is excluded from this comparison; finite listening separately keeps
// an already published exact conversation immutable across settings changes.
func (p *Producer) reusableProductionChoice(ctx context.Context, channel domain.Channel, choice selected) (bool, error) {
	reusable, err := p.reusableListeningChoice(ctx, channel, choice)
	if err != nil || !reusable {
		return false, err
	}
	fingerprint := p.lengthFingerprint(ctx, dialogueFingerprint(channel, p.schedulingText()))
	if choice.previous.DialogueConfigFingerprint != "" {
		return choice.previous.DialogueConfigFingerprint == fingerprint, nil
	}
	// Legacy cache identities already contain the original writer plus cast
	// and cap. The startup scheduling identity preserves that exact comparison.
	key := domain.Hash("station-segment-v1", choice.story.ID, choice.evidenceKey, fingerprint, domain.JSONHash(choice.previous.Memories))
	legacy := domain.Hash("segment-v3", choice.story.ID, fmt.Sprint(choice.previous.Development()), fingerprint, domain.JSONHash(choice.previous.Memories))
	return choice.previous.CacheKey == key || choice.previous.CacheKey == legacy, nil
}
