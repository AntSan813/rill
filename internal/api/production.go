package api

import (
	"context"
	"errors"
	"net/http"
	"sort"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

func (s *Server) hasGeneratedProviders() bool {
	return s.hasGeneratedProvidersContext(context.Background())
}

func (s *Server) hasGeneratedProvidersContext(ctx context.Context) bool {
	ctx = s.pinModels(ctx)
	if s.Producer != nil {
		if text := s.Producer.TextProviderFor(ctx, domain.RoleWriter); text != nil && text.Info().Mode == "generated" {
			return true
		}
	}
	if s.Audio != nil {
		if speech := s.Audio.SpeechProvider(ctx); speech != nil && speech.Info().Mode == "generated" {
			return true
		}
	}
	return false
}

func (s *Server) productionAdmissionState(ctx context.Context, station string) (usage.AdmissionState, error) {
	at := s.now()
	state, err := s.Store.AdmissionState(ctx, station, at, s.Production.RequireAccount)
	if err == nil {
		running := s.Production.Running()
		err = usage.CheckAdmission(state, running, true, at)
		if err == nil {
			err = usage.CheckAdmission(state, running, false, at)
		}
	}
	// Status reads cannot distinguish another job from this listener's own
	// retained preparation. Capacity still applies when new work is admitted.
	if blocked, ok := usage.Blocked(err); ok && temporaryProductionBlock(blocked.Code) {
		err = nil
	}
	return state, err
}

func temporaryProductionBlock(code string) bool { return code == "generation_busy" }

func productionAdmin(w http.ResponseWriter, r *http.Request) bool {
	if !localAdmin(r) {
		apiError(w, 403, "admin_required", "Only an administrator can configure usage limits.")
		return false
	}
	return true
}

func (s *Server) productionStatus(w http.ResponseWriter, r *http.Request) {
	if !productionAdmin(w, r) {
		return
	}
	actor, ok := s.listenerActor(w, r)
	if !ok {
		return
	}
	actor = requestActor(r)
	report, err := s.Store.ProductionReportAt(r.Context(), s.now())
	if err != nil {
		s.fail(w, err)
		return
	}
	channels, err := s.Store.Channels(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	stations := productionStationRows(report.Stations, channels, actor)
	weekly := store.WeeklyUsageReport{}
	if report.UsageLimits != nil {
		weekly = *report.UsageLimits
	} else {
		weekly, err = s.Store.WeeklyUsage(r.Context(), report.Policy, s.now())
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	response := struct {
		store.ProductionReport
		Policy      productionPolicyView    `json:"policy"`
		Stations    []productionStation     `json:"stations"`
		UsageLimits store.WeeklyUsageReport `json:"usage_limits"`
	}{report, publicProductionPolicy(report.Policy), stations, weekly}
	running := usage.Running{PayerAttempts: map[string]int{}, PayerJobs: map[string]int{}}
	if s.Production != nil {
		running = s.Production.Running()
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, 200, map[string]any{"controls_enabled": s.Production != nil, "admission_unit": "estimated_usd", "concurrency_scope": "shared_sqlite", "hard_dollar_limit_supported": false, "report": response, "in_flight": running})
}

type productionStation struct {
	store.StationProduction
	Name string `json:"name"`
}

func productionStationRows(totals []store.StationProduction, channels []domain.Channel, actor string) []productionStation {
	byID := map[string]domain.Channel{}
	for _, channel := range channels {
		byID[channel.ID] = channel
	}
	rows := []productionStation{}
	private := productionStation{Name: "Other listeners' private stations", StationProduction: store.StationProduction{Stages: map[string]int64{}}}
	for _, station := range totals {
		channel, exists := byID[station.StationID]
		if exists && channel.HiddenFrom(actor) {
			private.Totals.Merge(station.Totals)
			for stage, charged := range station.Stages {
				private.Stages[stage] += charged
			}
			continue
		}
		name := "Deleted station"
		if station.StationID == "" {
			name = "No station"
		} else if exists {
			name = channel.Name
		}
		rows = append(rows, productionStation{StationProduction: station, Name: name})
	}
	if private.Totals.Charged > 0 {
		rows = append(rows, private)
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Totals.Charged > rows[j].Totals.Charged })
	return rows
}

func (s *Server) updateProduction(w http.ResponseWriter, r *http.Request) {
	if !productionAdmin(w, r) {
		return
	}
	var body struct {
		Version      int                     `json:"version"`
		Stopped      *bool                   `json:"stopped"`
		Limits       *usage.ProductionLimits `json:"limits"`
		Weekly       *usage.WeeklyLimits     `json:"weekly"`
		AIStoryJudge *bool                   `json:"ai_story_judge"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Stopped == nil && body.Limits == nil && body.AIStoryJudge == nil && body.Weekly == nil || body.Weekly != nil && !body.Weekly.Valid() {
		apiError(w, 400, "invalid_production_policy", "Supply a pause change or valid weekly station and Shared usage limits.")
		return
	}
	policy, err := s.Store.ProductionPolicy(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	if body.Limits != nil {
		valid := body.Limits.Valid()
		if body.Weekly != nil || policy.Weekly != nil {
			valid = body.Limits.ConcurrencyValid()
		}
		if !valid {
			apiError(w, 400, "invalid_production_policy", "Supply valid process and payer concurrency values and applicable usage limits.")
			return
		}
	}
	if body.Stopped != nil {
		policy.Stopped = *body.Stopped
	}
	if body.Limits != nil {
		policy.Limits = body.Limits
	}
	if body.Weekly != nil {
		policy.Weekly = body.Weekly
	}
	if body.AIStoryJudge != nil {
		policy.AIStoryJudge = body.AIStoryJudge
	}
	updated, err := s.Store.SaveProductionPolicyAt(r.Context(), policy, body.Version, s.now())
	if errors.Is(err, store.ErrConflict) {
		apiError(w, 409, "production_policy_changed", "Usage limits changed. Read the current version before saving.")
		return
	}
	if errors.Is(err, store.ErrInvalidProductionBudget) {
		apiError(w, 400, "invalid_production_policy", "Choose valid weekly usage limits and an IANA timezone.")
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, 200, publicProductionPolicy(updated))
}

func (s *Server) stationProductionStatus(w http.ResponseWriter, r *http.Request) {
	producer, ok := s.requestChannel(w, r, r.PathValue("id"), false)
	if !ok {
		return
	}
	channel, err := s.Store.Channel(r.Context(), producer.SnapshotChannel().ID)
	if err != nil {
		s.fail(w, err)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	actor, ok := s.listenerActor(w, r)
	if !ok {
		return
	}
	var budget *productionBudgetView
	if !s.channelVisible(channel, actor) {
		apiError(w, 404, "not_found", "This station does not exist.")
		return
	}
	if s.channelEditable(channel, actor, r) {
		state, err := s.Store.StationProductionBudgetAt(r.Context(), channel.ID, s.Auth != nil, s.now())
		if err == nil {
			value := s.productionBudgetValue(state, true)
			budget = &value
		} else if _, blocked := usage.Blocked(err); !blocked {
			s.fail(w, err)
			return
		}
	}
	if err := s.stationProductionCapability(r.Context(), channel.ID); err != nil {
		if blocked, ok := usage.Blocked(err); ok {
			writeJSON(w, 200, map[string]any{"channel_id": channel.ID, "controls_enabled": s.Production != nil, "state": "blocked", "reason": blocked.Code, "message": blocked.Message, "budget": budget, "hard_dollar_limit_supported": false})
		} else {
			s.fail(w, err)
		}
		return
	}
	if s.Production == nil {
		writeJSON(w, 200, map[string]any{"channel_id": channel.ID, "controls_enabled": false, "state": "local_uncontrolled", "budget": budget, "hard_dollar_limit_supported": false})
		return
	}
	if !s.hasGeneratedProviders() {
		writeJSON(w, 200, map[string]any{"channel_id": channel.ID, "controls_enabled": true, "state": "non_generated", "budget": budget, "hard_dollar_limit_supported": false})
		return
	}
	state, err := s.productionAdmissionState(r.Context(), channel.ID)
	result := map[string]any{"channel_id": channel.ID, "controls_enabled": true, "state": "ready", "budget": budget, "hard_dollar_limit_supported": false}
	if blocked, ok := usage.Blocked(err); ok {
		result["state"], result["reason"], result["message"] = "blocked", blocked.Code, blocked.Message
	} else if err != nil {
		s.fail(w, err)
		return
	}
	if s.channelEditable(channel, actor, r) {
		result["payer_id"] = state.PayerID
		result["policy_version"] = state.Policy.Version
		if allowance, ok := state.Policy.Allowance(state.PayerID); state.Policy.Weekly == nil && ok && allowance.BudgetMicroUSD != nil {
			result["allowance"], result["charged_microusd"], result["remaining_microusd"] = allowance, state.PayerUsed, max(0, *allowance.BudgetMicroUSD-state.PayerUsed)
			result["unknown_charge"] = state.PayerUnknownCharges
			if state.PayerUnknownCharges > 0 {
				result["remaining_microusd"] = usage.MicroUSD(0)
			}
			result["period_start"], result["period_end"] = state.Policy.Limits.PeriodStart, state.Policy.Limits.PeriodEnd
		}
	}
	writeJSON(w, 200, result)
}
