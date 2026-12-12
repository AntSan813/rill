package editorial

import (
	"context"
	"fmt"

	"github.com/AntSan813/rill/internal/domain"
)

const (
	developerShortFingerprint = "developer-length-short-v1"
)

type developerSettingsContextKey struct{}

func WithDeveloperSettings(ctx context.Context, settings domain.DeveloperSettings) context.Context {
	return context.WithValue(ctx, developerSettingsContextKey{}, settings)
}

func (p *Producer) WorkflowDeveloperSettings(ctx context.Context) (domain.DeveloperSettings, error) {
	return p.developerSettings(ctx)
}

// PinDeveloperSettings makes the cache identity and its writing request use
// the same policy even when an administrator saves while a job is queued.
func (p *Producer) PinDeveloperSettings(ctx context.Context) (context.Context, error) {
	if _, ok := ctx.Value(developerSettingsContextKey{}).(domain.DeveloperSettings); ok {
		return ctx, nil
	}
	settings, err := p.developerSettings(ctx)
	if err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, developerSettingsContextKey{}, settings), nil
}

func (p *Producer) developerSettings(ctx context.Context) (domain.DeveloperSettings, error) {
	if settings, ok := ctx.Value(developerSettingsContextKey{}).(domain.DeveloperSettings); ok {
		return settings, nil
	}
	if reader, ok := p.Store.(interface {
		DeveloperSettings(context.Context) (domain.DeveloperSettings, error)
	}); ok {
		return reader.DeveloperSettings(ctx)
	}
	return domain.DefaultDeveloperSettings(), nil
}

// LengthFingerprint leaves the normal policy's historical identities intact.
// Deep retains station preferences too, so only Short introduces another cap.
func (p *Producer) LengthFingerprint(ctx context.Context) string {
	settings, err := p.developerSettings(ctx)
	if err != nil {
		// Generation boundaries return the read error. A read-only identity
		// must not accidentally advertise a normal-policy cache on failure.
		return "developer-length-unavailable"
	}
	if settings.StoryLength == "short" {
		return developerShortFingerprint
	}
	return ""
}

func (p *Producer) lengthFingerprint(ctx context.Context, base string) string {
	if cap := p.LengthFingerprint(ctx); cap != "" {
		return domain.Hash(base, cap)
	}
	return base
}

func groupedNumber(value int) string {
	text := fmt.Sprint(value)
	for at := len(text) - 3; at > 0; at -= 3 {
		text = text[:at] + "," + text[at:]
	}
	return text
}
