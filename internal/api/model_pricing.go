package api

import (
	"context"
	"errors"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/usage"
)

var errPricingChanged = errors.New("pricing revision changed")
var errInvalidPricing = errors.New("invalid model prices")

func pricingKey(info providers.Info) string {
	return (usage.Rate{Provider: info.Name, Model: info.Model, Namespace: info.Namespace}).Key()
}

func modelInfos(pair providers.Snapshot) []providers.Info {
	infos := []providers.Info{pair.Text.Info(), pair.Speech.Info()}
	for _, role := range domain.TextRoles() {
		infos = append(infos, pair.TextProviderFor(role).Info())
	}
	return infos
}

func requireModelRates(settings usage.PricingSettings, infos []providers.Info, at time.Time) error {
	for _, info := range infos {
		if info.Mode != "generated" {
			continue
		}
		rate := settings.Rate(usage.Operation{Provider: info.Name, Model: info.Model, Namespace: info.Namespace}, at)
		if rate == nil || !rate.Valid() {
			return usage.Denied("model_unpriced")
		}
	}
	return nil
}

func mergePricing(settings usage.PricingSettings, edits []usage.Rate, allowed map[string]bool) (usage.PricingSettings, error) {
	if len(edits) > 32 {
		return settings, errInvalidPricing
	}
	settings.Rates = append([]usage.Rate(nil), settings.Rates...)
	seen := map[string]bool{}
	for _, rate := range edits {
		if rate.InputPerMillion == "" || rate.OutputPerMillion == "" || rate.CachedInputPerMillion == "" || !rate.Valid() || !allowed[rate.Key()] || seen[rate.Key()] {
			return settings, errInvalidPricing
		}
		seen[rate.Key()] = true
		rate.Source = "Custom rate"
		found := false
		for i, old := range settings.Rates {
			if old.Key() == rate.Key() {
				settings.Rates[i], found = rate, true
				break
			}
		}
		if !found {
			settings.Rates = append(settings.Rates, rate)
		}
	}
	return settings, nil
}

func (s *Server) modelPricing(ctx context.Context, pair providers.Snapshot, version int, edits []usage.Rate) (*usage.PricingSettings, error) {
	settings, err := s.Store.PricingSettings(ctx)
	if err != nil {
		return nil, err
	}
	if len(edits) > 0 && (version < 1 || version != settings.Version) {
		return nil, errPricingChanged
	}
	infos := modelInfos(pair)
	allowed := map[string]bool{}
	for _, info := range infos {
		if info.Mode == "generated" {
			allowed[pricingKey(info)] = true
		}
	}
	updated, err := mergePricing(settings, edits, allowed)
	if err != nil {
		return nil, err
	}
	if err := requireModelRates(updated, infos, s.now()); err != nil {
		return nil, err
	}
	if domain.JSONHash(settings.Rates) == domain.JSONHash(updated.Rates) {
		return nil, nil
	}
	return &updated, nil
}
