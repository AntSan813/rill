package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

// Raw restriction collections contain private station identities. Ordinary
// administrator responses expose funding/Stop only, including mutation replies.
type productionPolicyView struct {
	Version          int                     `json:"version"`
	Stopped          bool                    `json:"stopped"`
	Limits           *usage.ProductionLimits `json:"limits"`
	WeeklyConfigured bool                    `json:"weekly_configured"`
	AIStoryJudge     bool                    `json:"ai_story_judge"`
}

func publicProductionPolicy(policy usage.ProductionPolicy) productionPolicyView {
	return productionPolicyView{policy.Version, policy.Stopped, policy.Limits, policy.Weekly != nil, policy.StoryJudgeEnabled()}
}

type productionBudgetView struct {
	Weekly                   bool            `json:"weekly"`
	Timezone                 string          `json:"timezone,omitempty"`
	PendingTimezone          string          `json:"pending_timezone,omitempty"`
	TimezoneEffectiveAt      *time.Time      `json:"timezone_effective_at,omitempty"`
	Version                  int             `json:"version"`
	Stopped                  bool            `json:"stopped"`
	ControlsEnabled          bool            `json:"controls_enabled"`
	PeriodStart              *time.Time      `json:"period_start,omitempty"`
	PeriodEnd                *time.Time      `json:"period_end,omitempty"`
	AdministratorAllowance   *usage.MicroUSD `json:"administrator_allowance_microusd"`
	ParentCap                *usage.MicroUSD `json:"parent_cap_microusd"`
	Budget                   *usage.MicroUSD `json:"budget_microusd"`
	EffectiveCap             *usage.MicroUSD `json:"effective_cap_microusd"`
	Charged                  usage.MicroUSD  `json:"charged_microusd"`
	Remaining                *usage.MicroUSD `json:"remaining_microusd"`
	UnknownCharge            int64           `json:"unknown_charge"`
	State                    string          `json:"state"`
	Reason                   string          `json:"reason,omitempty"`
	Message                  string          `json:"message,omitempty"`
	HardDollarLimitSupported bool            `json:"hard_dollar_limit_supported"`
}

func smallerBudget(parent, cap *usage.MicroUSD) *usage.MicroUSD {
	if parent == nil {
		return nil
	} // A restriction cannot create funding.
	value := *parent
	if cap != nil {
		value = min(value, *cap)
	}
	return &value
}

func budgetLeft(budget *usage.MicroUSD, used usage.MicroUSD, unknown int64) *usage.MicroUSD {
	if budget == nil || unknown != 0 {
		return nil
	}
	value := max(usage.MicroUSD(0), *budget-used)
	return &value
}

func (s *Server) productionBudgetValue(state usage.AdmissionState, station bool) productionBudgetView {
	policy := state.Policy
	value := productionBudgetView{Version: policy.Version, Stopped: policy.Stopped, ControlsEnabled: s.Production != nil, Budget: policy.OwnerCap(state.PayerID), Charged: state.PayerUsed, UnknownCharge: state.PayerUnknownCharges, State: "ready"}
	if policy.Limits != nil {
		value.PeriodStart, value.PeriodEnd = &policy.Limits.PeriodStart, &policy.Limits.PeriodEnd
		if allowance, ok := policy.Allowance(state.PayerID); ok {
			value.AdministratorAllowance = allowance.BudgetMicroUSD
		}
	}
	value.ParentCap = value.AdministratorAllowance
	value.EffectiveCap = smallerBudget(value.ParentCap, value.Budget)
	value.Remaining = budgetLeft(value.EffectiveCap, state.PayerUsed, state.PayerUnknownCharges)
	if station {
		value.ParentCap = value.EffectiveCap
		value.Budget = policy.StationCap(state.StationID)
		value.EffectiveCap = smallerBudget(value.ParentCap, value.Budget)
		value.Charged, value.UnknownCharge = state.StationUsed, state.StationUnknownCharges
		if value.Budget != nil {
			value.Remaining = smallerBudget(value.Remaining, budgetLeft(value.Budget, state.StationUsed, state.StationUnknownCharges))
		}
		if value.UnknownCharge != 0 {
			value.Remaining = nil
		}
	}
	if policy.Weekly != nil {
		weekly := policy.Weekly
		start, end := policy.Window(s.now())
		limit := weekly.Station(state.StationID)
		effective := weekly.Effective(state.StationID)
		value.Weekly, value.Timezone = true, weekly.ZoneAt(s.now())
		value.PendingTimezone, value.TimezoneEffectiveAt = weekly.PendingChange(s.now())
		value.PeriodStart, value.PeriodEnd = &start, &end
		value.AdministratorAllowance, value.ParentCap = &limit.AdminMicroUSD, &limit.AdminMicroUSD
		value.Budget, value.EffectiveCap = limit.OwnerMicroUSD, &effective
		value.Charged, value.UnknownCharge = state.StationUsed, state.StationUnknownCharges
		value.Remaining = budgetLeft(&effective, state.StationUsed, state.StationUnknownCharges)
	}
	if !value.ControlsEnabled {
		value.State = "local_uncontrolled"
	} else if !s.hasGeneratedProviders() {
		value.State = "non_generated"
	} else if err := usage.CheckAdmission(state, usage.Running{}, false, s.now()); err != nil {
		if blocked, ok := usage.Blocked(err); ok {
			value.State, value.Reason, value.Message = "blocked", blocked.Code, blocked.Message
		}
	}
	return value
}

type productionBudgetPatch struct {
	Version int             `json:"version"`
	Budget  json.RawMessage `json:"budget_microusd"`
}

func readProductionBudget(w http.ResponseWriter, r *http.Request) (productionBudgetPatch, *usage.MicroUSD, bool) {
	var body productionBudgetPatch
	var budget *usage.MicroUSD
	if !decode(w, r, &body) {
		return body, nil, false
	}
	if body.Version < 1 || len(body.Budget) == 0 || json.Unmarshal(body.Budget, &budget) != nil || budget != nil && (*budget < 0 || *budget > usage.MaxMicroUSD) {
		apiError(w, 400, "invalid_production_budget", "Supply the current version and budget_microusd as a supported nonnegative integer, or null to inherit the administrator limit.")
		return body, nil, false
	}
	return body, budget, true
}

func (s *Server) productionBudgetError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrConflict):
		apiError(w, 409, "production_policy_changed", "Usage limits changed. Read the current version before saving.")
	case errors.Is(err, store.ErrProductionBudgetAccess):
		apiError(w, 403, "station_read_only", "Only the station's owner or an authorized administrator can edit its usage limit.")
	case errors.Is(err, auth.ErrUnauthorized):
		apiError(w, 401, "authentication_required", "Sign in with an active account.")
	case errors.Is(err, store.ErrInvalidProductionBudget):
		apiError(w, 400, "invalid_production_budget", err.Error())
	default:
		s.fail(w, err)
	}
}

func (s *Server) ownProductionBudget(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.listenerActor(w, r)
	if !ok {
		return
	}
	state, err := s.Store.OwnerProductionBudget(r.Context(), actor, s.Auth != nil)
	if err != nil {
		s.productionBudgetError(w, err)
		return
	}
	if state.Policy.Weekly != nil {
		apiError(w, 410, "station_usage_limits", "Usage limits belong to stations. Open Studio → Usage limit.")
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, 200, s.productionBudgetValue(state, false))
}

func (s *Server) updateOwnProductionBudget(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.listenerActor(w, r)
	if !ok {
		return
	}
	body, budget, ok := readProductionBudget(w, r)
	if !ok {
		return
	}
	_, err := s.Store.SaveOwnerProductionBudget(r.Context(), actor, s.Auth != nil, body.Version, budget)
	if err != nil {
		s.productionBudgetError(w, err)
		return
	}
	s.ownProductionBudget(w, r)
}

func (s *Server) updateStationProductionBudget(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requestChannel(w, r, r.PathValue("id"), true); !ok {
		return
	}
	actor, ok := s.listenerActor(w, r)
	if !ok {
		return
	}
	body, budget, ok := readProductionBudget(w, r)
	if !ok {
		return
	}
	_, err := s.Store.SaveStationProductionBudget(r.Context(), r.PathValue("id"), actor, s.Auth != nil, localAdmin(r), body.Version, budget)
	if err != nil {
		s.productionBudgetError(w, err)
		return
	}
	// Recheck live station visibility for the scoped readback too.
	s.stationProductionStatus(w, r)
}
