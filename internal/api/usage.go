package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

type pricedModel struct {
	providers.Info
	Role              string      `json:"role"`
	Rate              *usage.Rate `json:"rate"`
	TrackingAvailable bool        `json:"tracking_available"`
}

func (s *Server) pricingModels(ctx context.Context, settings usage.PricingSettings) []pricedModel {
	ctx = s.pinModels(ctx)
	speech := s.Audio.SpeechProvider(ctx)
	models := []pricedModel{}
	type roleProvider struct {
		provider any
		info     providers.Info
		role     string
	}
	values := []roleProvider{}
	for _, role := range editorial.AIRoles() {
		text := s.Producer.TextProviderFor(ctx, role.ID)
		if text != nil {
			values = append(values, roleProvider{text, text.Info(), role.Label})
		}
	}
	// The default can be priced before assigning it to any text role.
	if s.Models != nil {
		text := s.Models.Current().Text
		if pair, ok := providers.SnapshotFromContext(ctx); ok {
			text = pair.Text
		}
		values = append(values, roleProvider{text, text.Info(), "Default text"})
	}
	values = append(values, roleProvider{speech, speech.Info(), "Host voices"})
	for _, value := range values {
		if value.info.Mode != "generated" {
			continue
		}
		rate := settings.Rate(usage.Operation{Provider: value.info.Name, Model: value.info.Model, Namespace: value.info.Namespace}, s.now())
		tracking := providers.UsageTrackingAvailable(value.provider)
		models = append(models, pricedModel{Info: value.info, Role: value.role, Rate: rate, TrackingAvailable: tracking})
	}
	for _, info := range providers.DecisionModels() {
		rate := settings.Rate(usage.Operation{Provider: info.Name, Model: info.Model, Namespace: info.Namespace}, s.now())
		role := map[string]string{providers.JevModel: "Jev comparison", providers.LunaModel: "Luna comparison", providers.HaikuModel: "Haiku comparison"}[info.Model]
		models = append(models, pricedModel{Info: info, Role: role, Rate: rate, TrackingAvailable: true})
	}
	return models
}

func (s *Server) usage(w http.ResponseWriter, r *http.Request) {
	days := 30
	if value := r.URL.Query().Get("days"); value != "" {
		var err error
		days, err = strconv.Atoi(value)
		if err != nil || (days != 1 && days != 7 && days != 30 && days != 0) {
			apiError(w, 400, "invalid_period", "Choose 1, 7, 30 days, or 0 for all recorded usage.")
			return
		}
	}
	station := r.URL.Query().Get("station")
	if station != "" {
		if _, ok := s.requestChannel(w, r, station, false); !ok {
			return
		}
	}
	settings, err := s.Store.PricingSettings(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	from := settings.TrackingStartedAt
	if days > 0 {
		from = s.now().Add(-time.Duration(days) * 24 * time.Hour)
	}
	events, err := s.Store.UsageEvents(r.Context(), from, station)
	if err != nil {
		s.fail(w, err)
		return
	}
	result := usage.Summarize(events)
	recent := events
	if len(recent) > 12 {
		recent = recent[:12]
	}
	writeJSON(w, 200, struct {
		usage.Summary
		Days              int           `json:"days"`
		From              time.Time     `json:"from"`
		TrackingStartedAt time.Time     `json:"tracking_started_at"`
		RecordingFailures int64         `json:"recording_failures"`
		Recent            []usage.Event `json:"recent"`
	}{result, days, from, settings.TrackingStartedAt, s.Store.UsageFailures(), recent})
}

func (s *Server) pricing(w http.ResponseWriter, r *http.Request) {
	settings, err := s.Store.PricingSettings(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"settings": settings, "models": s.pricingModels(r.Context(), settings)})
}

func (s *Server) updatePricing(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Version int          `json:"version"`
		Rates   []usage.Rate `json:"rates"`
	}
	if !decode(w, r, &body) {
		return
	}
	if len(body.Rates) == 0 || len(body.Rates) > 32 {
		apiError(w, 400, "invalid_pricing", "Save between 1 and 32 model rates.")
		return
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	settings, err := s.Store.PricingSettings(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	if body.Version < 1 || body.Version != settings.Version {
		apiError(w, 409, "pricing_changed", "Prices changed in another window. Reload rates before saving.")
		return
	}
	known := map[string]bool{}
	for _, model := range s.pricingModels(r.Context(), settings) {
		known[(usage.Rate{Provider: model.Name, Model: model.Model, Namespace: model.Namespace}).Key()] = true
	}
	settings, err = mergePricing(settings, body.Rates, known)
	if err != nil {
		apiError(w, 400, "invalid_pricing", "Enter input, output and cached-input prices between 0 and 10000 for configured models, without duplicates.")
		return
	}
	updated, err := s.Store.SavePricing(r.Context(), settings, body.Version)
	if errors.Is(err, store.ErrConflict) {
		apiError(w, 409, "pricing_changed", "Prices changed in another window. Reload rates before saving.")
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"settings": updated, "models": s.pricingModels(r.Context(), updated)})
}
