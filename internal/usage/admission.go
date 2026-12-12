package usage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/AntSan813/rill/internal/plans"
)

// ProductionPolicy keeps legacy admission until weekly limits are explicitly saved.
type ProductionPolicy struct {
	Weekly       *WeeklyLimits      `json:"weekly,omitempty"`
	Version      int                `json:"version"`
	Stopped      bool               `json:"stopped"`
	Limits       *ProductionLimits  `json:"limits"`
	OwnerCaps    []OwnerBudgetCap   `json:"owner_caps,omitempty"`
	StationCaps  []StationBudgetCap `json:"station_caps,omitempty"`
	AIStoryJudge *bool              `json:"ai_story_judge,omitempty"`
}

func (policy ProductionPolicy) StoryJudgeEnabled() bool {
	return policy.AIStoryJudge == nil || *policy.AIStoryJudge
}

// Restrictions share the administrator's window and never allocate funding.
type OwnerBudgetCap struct {
	PayerID        string    `json:"payer_id"`
	BudgetMicroUSD *MicroUSD `json:"budget_microusd"`
}

type StationBudgetCap struct {
	StationID      string    `json:"station_id"`
	BudgetMicroUSD *MicroUSD `json:"budget_microusd"`
}

func (policy ProductionPolicy) RestrictionsValid() bool {
	owners, stations := map[string]bool{}, map[string]bool{}
	valid := func(id string, budget *MicroUSD, seen map[string]bool) bool {
		if id == "" || len(id) > 160 || strings.TrimSpace(id) != id || seen[id] || budget == nil || *budget < 0 || *budget > MaxMicroUSD {
			return false
		}
		seen[id] = true
		return true
	}
	for _, cap := range policy.OwnerCaps {
		if !valid(cap.PayerID, cap.BudgetMicroUSD, owners) {
			return false
		}
	}
	for _, cap := range policy.StationCaps {
		if !valid(cap.StationID, cap.BudgetMicroUSD, stations) {
			return false
		}
	}
	return true
}

func (policy ProductionPolicy) OwnerCap(payer string) *MicroUSD {
	for _, cap := range policy.OwnerCaps {
		if cap.PayerID == payer {
			return cap.BudgetMicroUSD
		}
	}
	return nil
}

func (policy ProductionPolicy) StationCap(station string) *MicroUSD {
	for _, cap := range policy.StationCaps {
		if cap.StationID == station {
			return cap.BudgetMicroUSD
		}
	}
	return nil
}

type ProductionLimits struct {
	PeriodStart        time.Time        `json:"period_start"`
	PeriodEnd          time.Time        `json:"period_end"`
	BudgetMicroUSD     *MicroUSD        `json:"budget_microusd,omitempty"`
	Attempts           int64            `json:"attempts,omitempty"` // Legacy policy input only; never limits work.
	ConcurrentAttempts int              `json:"concurrent_attempts"`
	ConcurrentJobs     int              `json:"concurrent_jobs"`
	Payers             []PayerAllowance `json:"payers"`
}

type PayerAllowance struct {
	PayerID            string    `json:"payer_id"` // "platform", an account ID, or local:<prototype owner>.
	BudgetMicroUSD     *MicroUSD `json:"budget_microusd,omitempty"`
	Attempts           int64     `json:"attempts,omitempty"` // Legacy policy input only.
	ConcurrentAttempts int       `json:"concurrent_attempts"`
	ConcurrentJobs     int       `json:"concurrent_jobs"`
}

func (limits ProductionLimits) Valid() bool {
	if !limits.ConcurrencyValid() || limits.PeriodStart.IsZero() || !limits.PeriodEnd.After(limits.PeriodStart) || limits.BudgetMicroUSD == nil || *limits.BudgetMicroUSD < 1 || *limits.BudgetMicroUSD > MaxMicroUSD || len(limits.Payers) == 0 {
		return false
	}
	for _, payer := range limits.Payers {
		if payer.BudgetMicroUSD == nil || *payer.BudgetMicroUSD < 0 || *payer.BudgetMicroUSD > MaxMicroUSD {
			return false
		}
	}
	return true
}

func (limits ProductionLimits) ConcurrencyValid() bool {
	if limits.ConcurrentAttempts < 1 || limits.ConcurrentJobs < 1 {
		return false
	}
	seen := map[string]bool{}
	for _, payer := range limits.Payers {
		if payer.PayerID == "" || len(payer.PayerID) > 160 || strings.TrimSpace(payer.PayerID) != payer.PayerID || seen[payer.PayerID] || payer.ConcurrentAttempts < 1 || payer.ConcurrentJobs < 1 {
			return false
		}
		seen[payer.PayerID] = true
	}
	return true
}

func (policy ProductionPolicy) Allowance(payerID string) (PayerAllowance, bool) {
	if policy.Limits != nil {
		for _, payer := range policy.Limits.Payers {
			if payer.PayerID == payerID {
				return payer, true
			}
		}
	}
	return PayerAllowance{}, false
}

type AdmissionError struct {
	Code    string
	Message string
}

func (err *AdmissionError) Error() string { return err.Message }

func Blocked(err error) (*AdmissionError, bool) {
	var blocked *AdmissionError
	ok := errors.As(err, &blocked)
	return blocked, ok
}

func Denied(code string) *AdmissionError {
	messages := map[string]string{
		"plan_required":              plans.Message(plans.NewProduction),
		"production_unconfigured":    "An administrator must set usage limits before AI work can resume.",
		"production_period_inactive": "The saved usage limit period has ended. An administrator can set weekly limits.",
		"production_stopped":         "An administrator has stopped new production. Existing recordings remain available.",
		"payer_unavailable":          "This station has no authorized production payer.",
		"payer_not_allowed":          "This station's payer has no configured dollar budget.",
		"allowance_exhausted":        "This call would exceed the station owner's usage limit. An administrator can review Usage limits.",
		"platform_cap":               "This call would exceed the service's usage limit. An administrator can review Usage limits.",
		"owner_budget_exhausted":     "This call would exceed the station owner's saved usage limit. An administrator can review Usage limits.",
		"station_budget_exhausted":   "This call would exceed this station’s usage limit. Review it in Studio → Usage limit.",
		"shared_budget_exhausted":    "Shared AI work has reached its weekly usage limit. An administrator can review Usage limits.",
		"model_unpriced":             "This model has no price. Set its rate in Admin → Production → Costs before trying again.",
		"cost_bound_unavailable":     "This request has no valid cost estimate. Check the model and request limits before trying again.",
		"production_cost_unknown":    "Earlier calls in this window have no cost or reservation. Review the ledger and review Usage limits before trying again.",
		"generation_busy":            "Production has reached its concurrency limit. Try again after an active job finishes.",
	}
	message, ok := messages[code]
	if !ok {
		panic(fmt.Sprintf("unknown production admission code %q", code))
	}
	return &AdmissionError{Code: code, Message: message}
}

// Admission stays in the existing provider-attempt ledger. A reserved row may
// have reached a provider, so crash recovery never frees its reserved cost.
type Admission struct {
	PayerID          string    `json:"payer_id"`
	PolicyVersion    int       `json:"policy_version"`
	PeriodStart      time.Time `json:"period_start"`
	PeriodEnd        time.Time `json:"period_end"`
	State            string    `json:"state"` // reserved or settled observation; unknown outcomes retain their cost bound.
	ReservedMicroUSD *MicroUSD `json:"reserved_microusd,omitempty"`
	ChargedMicroUSD  *MicroUSD `json:"charged_microusd,omitempty"`
}

type AdmissionState struct {
	Policy                ProductionPolicy
	PayerID               string
	StationID             string
	Stage                 string
	SharedUsed            MicroUSD
	SharedUnknownCharges  int64
	GlobalUsed            MicroUSD
	PayerUsed             MicroUSD
	StationUsed           MicroUSD
	UnknownCharges        int64
	PayerUnknownCharges   int64
	StationUnknownCharges int64
	Reservation           MicroUSD
}

// Running counts renewable concurrency slots, separately from retained attempt
// charges. SQLite-backed gates share these counts across application processes.
type Running struct {
	Attempts      int            `json:"attempts"`
	Jobs          int            `json:"jobs"`
	PayerAttempts map[string]int `json:"payer_attempts"`
	PayerJobs     map[string]int `json:"payer_jobs"`
}

// CheckAdmission is shared by dispatch, job admission and read-only status.
// The store supplies monetary state and repeats it atomically before reserving.
func CheckAdmission(state AdmissionState, running Running, job bool, at time.Time) error {
	policy := state.Policy
	if !policy.Configured() {
		return Denied("production_unconfigured")
	}
	if policy.Stopped {
		return Denied("production_stopped")
	}
	limits := policy.Limits
	if policy.Weekly == nil && (at.Before(limits.PeriodStart) || !at.Before(limits.PeriodEnd)) {
		return Denied("production_period_inactive")
	}
	if state.PayerID == "" {
		return Denied("payer_unavailable")
	}
	payer, allowed := policy.Allowance(state.PayerID)
	if policy.Weekly != nil {
		if !allowed {
			payer = PayerAllowance{ConcurrentAttempts: limits.ConcurrentAttempts, ConcurrentJobs: limits.ConcurrentJobs}
		}
		if state.UnknownCharges > 0 {
			return Denied("production_cost_unknown")
		}
		limit, used, code := policy.Weekly.Effective(state.StationID), state.StationUsed, "station_budget_exhausted"
		if SharedStage(state.Stage) {
			limit, used, code = policy.Weekly.SharedMicroUSD, state.SharedUsed, "shared_budget_exhausted"
		}
		if used >= limit || state.Reservation > limit-used {
			return Denied(code)
		}
	} else {
		if !allowed {
			return Denied("payer_not_allowed")
		}
		if state.UnknownCharges > 0 {
			return Denied("production_cost_unknown")
		}
		if state.GlobalUsed >= *limits.BudgetMicroUSD || state.Reservation > *limits.BudgetMicroUSD-state.GlobalUsed {
			return Denied("platform_cap")
		}
		if state.PayerUsed >= *payer.BudgetMicroUSD || state.Reservation > *payer.BudgetMicroUSD-state.PayerUsed {
			return Denied("allowance_exhausted")
		}
		for _, restriction := range []struct {
			cap  *MicroUSD
			used MicroUSD
			code string
		}{
			{policy.OwnerCap(state.PayerID), state.PayerUsed, "owner_budget_exhausted"},
			{policy.StationCap(state.StationID), state.StationUsed, "station_budget_exhausted"},
		} {
			if restriction.cap != nil && (restriction.used >= *restriction.cap || state.Reservation > *restriction.cap-restriction.used) {
				return Denied(restriction.code)
			}
		}
	}
	if job {
		if running.Jobs >= limits.ConcurrentJobs || running.PayerJobs[state.PayerID] >= payer.ConcurrentJobs {
			return Denied("generation_busy")
		}
	} else if running.Attempts >= limits.ConcurrentAttempts || running.PayerAttempts[state.PayerID] >= payer.ConcurrentAttempts {
		return Denied("generation_busy")
	}
	return nil
}

type AdmissionRepository interface {
	Recorder
	AdmissionState(context.Context, string, time.Time, bool) (AdmissionState, error)
	ReserveAttempt(context.Context, Operation, int, time.Time, bool, Running) (Event, error)
}

// SponsorSpotScope is the only stationless generated audio scope. It shares
// platform funding with system-owned stations; authorization remains in Store.
func SponsorSpotScope(operation Operation) bool {
	return operation.StationID == "" && operation.Stage == "sponsor_spot" && operation.ResourceID != ""
}

// Gate delegates allowance and concurrency checks to SQLite when the repository
// supports capacity leases. Local counts also support nonpersistent fixtures.
type Gate struct {
	Repository     AdmissionRepository
	RequireAccount bool
	Now            func() time.Time
	mu             sync.Mutex
	running        Running
	ownerID        string
}

func (gate *Gate) now() time.Time {
	if gate.Now != nil {
		return gate.Now().UTC()
	}
	return time.Now().UTC()
}

func (gate *Gate) init() {
	if gate.running.PayerAttempts == nil {
		gate.running.PayerAttempts = map[string]int{}
		gate.running.PayerJobs = map[string]int{}
	}
}

type jobScope struct {
	gate    *Gate
	station string
}
type jobScopeKey struct{}
type reservationKey struct{}

// BeginJob is called after a cache lookup and shared-job lookup. Nested work
// for the same station (for example segue text then speech) shares its slot.
func (gate *Gate) BeginJob(ctx context.Context) (context.Context, func(), error) {
	if gate == nil {
		return ctx, func() {}, nil
	}
	if err := ctx.Err(); err != nil {
		return ctx, nil, err
	}
	station := Scope(ctx).StationID
	if scope, ok := ctx.Value(jobScopeKey{}).(jobScope); ok && scope.gate == gate && scope.station == station {
		return ctx, func() {}, nil
	}
	gate.mu.Lock()
	defer gate.mu.Unlock()
	gate.init()
	at := gate.now()
	var state AdmissionState
	var err error
	var releaseCapacity func()
	if repository, ok := gate.Repository.(CapacityRepository); ok {
		lease := gate.newCapacityLease(at)
		state, err = repository.ReserveJob(ctx, station, at, gate.RequireAccount, lease)
		if err == nil {
			ctx = context.WithValue(ctx, jobCapacityKey{}, lease)
			ctx, releaseCapacity = gate.holdCapacity(ctx, repository, lease)
		}
	} else {
		state, err = gate.Repository.AdmissionState(ctx, station, at, gate.RequireAccount)
		if err == nil {
			err = CheckAdmission(state, BackgroundRunning(ctx, gate.running, state.PayerID), true, at)
		}
	}
	if err != nil {
		return ctx, nil, err
	}
	gate.running.Jobs++
	gate.running.PayerJobs[state.PayerID]++
	var once sync.Once
	release := func() {
		once.Do(func() {
			if releaseCapacity != nil {
				releaseCapacity()
			}
			gate.mu.Lock()
			defer gate.mu.Unlock()
			gate.running.Jobs--
			gate.running.PayerJobs[state.PayerID]--
		})
	}
	return context.WithValue(ctx, jobScopeKey{}, jobScope{gate: gate, station: station}), release, nil
}

// BeginAttempt persists its charge before Client.Do. Retries call this again.
// It returns a release for the live slot; settlement updates the monetary charge.
func (gate *Gate) BeginAttempt(ctx context.Context, attempt int) (context.Context, func(), error) {
	if err := ctx.Err(); err != nil {
		return ctx, nil, err
	}
	gate.mu.Lock()
	defer gate.mu.Unlock()
	gate.init()
	running := gate.running
	at := gate.now()
	repository, durable := gate.Repository.(CapacityRepository)
	var lease CapacityLease
	if durable {
		lease = gate.newCapacityLease(at)
		ctx = context.WithValue(ctx, attemptCapacityKey{}, lease)
	} else if IsBackground(ctx) {
		state, err := gate.Repository.AdmissionState(ctx, Scope(ctx).StationID, gate.now(), gate.RequireAccount)
		if err != nil {
			return ctx, nil, err
		}
		running = BackgroundRunning(ctx, running, state.PayerID)
	}
	event, err := gate.Repository.ReserveAttempt(ctx, Scope(ctx), attempt, at, gate.RequireAccount, running)
	if err != nil {
		return ctx, nil, err
	}
	payer := event.Admission.PayerID
	var releaseCapacity func()
	if durable {
		ctx, releaseCapacity = gate.holdCapacity(ctx, repository, lease)
	}
	gate.running.Attempts++
	gate.running.PayerAttempts[payer]++
	var once sync.Once
	release := func() {
		once.Do(func() {
			if releaseCapacity != nil {
				releaseCapacity()
			}
			gate.mu.Lock()
			defer gate.mu.Unlock()
			gate.running.Attempts--
			gate.running.PayerAttempts[payer]--
		})
	}
	return context.WithValue(ctx, reservationKey{}, event), release, nil
}

// Optional work leaves capacity for one listener even when it is already
// preparing another station. A single-slot policy therefore defers background
// preparation rather than occupying the listener's only slot.
func BackgroundRunning(ctx context.Context, running Running, payer string) Running {
	if !IsBackground(ctx) {
		return running
	}
	result := Running{Jobs: running.Jobs + 1, Attempts: running.Attempts + 1, PayerJobs: map[string]int{}, PayerAttempts: map[string]int{}}
	for id, count := range running.PayerJobs {
		result.PayerJobs[id] = count
	}
	for id, count := range running.PayerAttempts {
		result.PayerAttempts[id] = count
	}
	result.PayerJobs[payer]++
	result.PayerAttempts[payer]++
	return result
}

func Reservation(ctx context.Context) (Event, bool) {
	event, ok := ctx.Value(reservationKey{}).(Event)
	return event, ok
}

func (gate *Gate) Running() Running {
	if repository, ok := gate.Repository.(CapacityRepository); ok {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if running, err := repository.LiveCapacity(ctx, gate.now()); err == nil {
			return running
		}
	}
	gate.mu.Lock()
	defer gate.mu.Unlock()
	gate.init()
	result := Running{Attempts: gate.running.Attempts, Jobs: gate.running.Jobs, PayerAttempts: map[string]int{}, PayerJobs: map[string]int{}}
	for id, count := range gate.running.PayerAttempts {
		result.PayerAttempts[id] = count
	}
	for id, count := range gate.running.PayerJobs {
		result.PayerJobs[id] = count
	}
	return result
}
