package audio

import (
	"context"
	"errors"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

func (m *Manager) PinModels(ctx context.Context) context.Context {
	if m.Models != nil {
		return m.Models.Pin(ctx)
	}
	return ctx
}

func (m *Manager) SpeechProvider(ctx context.Context) providers.SpeechProvider {
	if pair, ok := providers.SnapshotFromContext(ctx); ok && pair.Speech != nil {
		return pair.Speech
	}
	if m.Models != nil {
		return m.Models.Current().Speech
	}
	return m.Speech
}

func (m *Manager) identities(ctx context.Context) []providers.Info {
	values := []providers.Info{}
	if speech := m.SpeechProvider(ctx); speech != nil {
		values = append(values, speech.Info())
	}
	if m.Models != nil {
		history := m.Models.SpeechHistory()
		for index := len(history) - 1; index >= 0; index-- {
			seen := false
			for _, value := range values {
				seen = seen || value == history[index]
			}
			if !seen {
				values = append(values, history[index])
			}
		}
	}
	return values
}

// Publication assets pin an immutable original script/cast/provider, including
// historical pronunciation. Keep these keys stable for cache reuse and rollback;
// final provider input is versioned separately in the speech PCM cache.
func segmentAudioKey(segment domain.Segment, hosts []domain.Host, identity providers.Info) string {
	return domain.Hash("segment-audio-v2", segment.ID, domain.JSONHash(segment.Turns), domain.JSONHash(hosts), identity.Fingerprint())
}

func showAudioKey(show domain.Show, hosts []domain.Host, identity providers.Info) string {
	return domain.Hash("show-audio-v2", show.ID, domain.JSONHash(hosts), identity.Fingerprint())
}

// Exact identity lookup never scans the cache directory or guesses a recording
// from another script/cast. The retained provider list has a fixed safety bound.
func (m *Manager) exactAsset(ctx context.Context, requested string, keyFor func(providers.Info) string) (Asset, error) {
	for _, identity := range m.identities(ctx) {
		key := keyFor(identity)
		if requested != "" && requested != key {
			continue
		}
		asset, err := m.lookup(key)
		if err == nil {
			return asset, nil
		}
		if !errors.Is(err, ErrNotReady) {
			return Asset{}, err
		}
	}
	return Asset{}, ErrNotReady
}

func (m *Manager) SegmentAssetContext(ctx context.Context, segment domain.Segment, hosts []domain.Host, key string) (Asset, error) {
	return m.exactAsset(ctx, key, func(identity providers.Info) string { return segmentAudioKey(segment, hosts, identity) })
}

func (m *Manager) ShowAssetContext(ctx context.Context, show domain.Show, hosts []domain.Host, key string) (Asset, error) {
	return m.exactAsset(ctx, key, func(identity providers.Info) string { return showAudioKey(show, hosts, identity) })
}
