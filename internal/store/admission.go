package store

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/usage"
)

// Historical payers and observations stay immutable. Known old estimates can
// populate the charge index; unknown old charges continue to fail closed.
func (s *Store) ensureAdmissionSchema(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, "PRAGMA table_info(usage_events)")
	if err != nil {
		return err
	}
	columns := map[string]bool{}
	for rows.Next() {
		var cid, required, primary int
		var name, kind string
		var defaultValue any
		if err := rows.Scan(&cid, &name, &kind, &required, &defaultValue, &primary); err != nil {
			rows.Close()
			return err
		}
		columns[name] = true
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, column := range []struct{ name, definition string }{
		{"admitted", "INTEGER NOT NULL DEFAULT 0"},
		{"payer_id", "TEXT NOT NULL DEFAULT ''"},
		{"settled", "INTEGER NOT NULL DEFAULT 1"},
		{"charged_microusd", "INTEGER"},
	} {
		if !columns[column.name] {
			if _, err := s.db.ExecContext(ctx, "ALTER TABLE usage_events ADD COLUMN "+column.name+" "+column.definition); err != nil {
				return err
			}
		}
	}
	if !s.applicationStartup {
		if err := s.backfillUsageCharges(ctx); err != nil {
			return err
		}
	}
	_, err = s.db.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS usage_admission_period ON usage_events(admitted,at,payer_id);
CREATE TABLE IF NOT EXISTS production_policy(id INTEGER PRIMARY KEY CHECK(id=1),version INTEGER NOT NULL,data TEXT NOT NULL);`)
	if err != nil {
		return err
	}
	raw, _ := json.Marshal(usage.ProductionPolicy{Version: 1, Stopped: true})
	_, err = s.db.ExecContext(ctx, "INSERT INTO production_policy(id,version,data) VALUES(1,1,?) ON CONFLICT(id) DO NOTHING", string(raw))
	return err
}

func (s *Store) backfillUsageCharges(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, "SELECT id,data FROM usage_events WHERE admitted=1 AND charged_microusd IS NULL")
	if err != nil {
		return err
	}
	type charge struct {
		id     int64
		amount usage.MicroUSD
	}
	charges := []charge{}
	for rows.Next() {
		var id int64
		var raw []byte
		var event usage.Event
		if err = rows.Scan(&id, &raw); err == nil {
			err = json.Unmarshal(raw, &event)
		}
		if err != nil {
			rows.Close()
			return err
		}
		if amount := usage.ChargeMicroUSD(event); amount != nil {
			charges = append(charges, charge{id, *amount})
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, charge := range charges {
		if _, err := s.db.ExecContext(ctx, "UPDATE usage_events SET charged_microusd=? WHERE id=? AND charged_microusd IS NULL", charge.amount, charge.id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) ProductionPolicy(ctx context.Context) (usage.ProductionPolicy, error) {
	return one[usage.ProductionPolicy](s.db.QueryRowContext(ctx, "SELECT data FROM production_policy WHERE id=1"))
}

func (s *Store) SaveProductionPolicy(ctx context.Context, policy usage.ProductionPolicy, expected int) (usage.ProductionPolicy, error) {
	return s.SaveProductionPolicyAt(ctx, policy, expected, time.Now())
}

func (s *Store) SaveProductionPolicyAt(ctx context.Context, policy usage.ProductionPolicy, expected int, at time.Time) (usage.ProductionPolicy, error) {
	// An omitted restriction collection must never erase an owner's saved cap.
	return s.mutateProductionPolicy(ctx, expected, func(q querier, current *usage.ProductionPolicy) error {
		current.Stopped = policy.Stopped
		if policy.Weekly != nil {
			if err := saveWeeklyLimits(ctx, q, current, *policy.Weekly, at); err != nil {
				return err
			}
		}
		if policy.Limits != nil {
			if current.Weekly == nil {
				current.Limits = policy.Limits
			} else {
				if !policy.Limits.ConcurrencyValid() {
					return ErrInvalidProductionBudget
				}
				if current.Limits == nil {
					current.Limits = &usage.ProductionLimits{}
				}
				current.Limits.ConcurrentAttempts = policy.Limits.ConcurrentAttempts
				current.Limits.ConcurrentJobs = policy.Limits.ConcurrentJobs
				for _, proposed := range policy.Limits.Payers {
					found := false
					for i := range current.Limits.Payers {
						payer := &current.Limits.Payers[i]
						if payer.PayerID == proposed.PayerID {
							payer.ConcurrentAttempts, payer.ConcurrentJobs = proposed.ConcurrentAttempts, proposed.ConcurrentJobs
							found = true
							break
						}
					}
					if !found {
						current.Limits.Payers = append(current.Limits.Payers, usage.PayerAllowance{PayerID: proposed.PayerID, ConcurrentAttempts: proposed.ConcurrentAttempts, ConcurrentJobs: proposed.ConcurrentJobs})
					}
				}
			}
		}
		if policy.AIStoryJudge != nil {
			value := *policy.AIStoryJudge
			current.AIStoryJudge = &value
		}
		return nil
	})
}

func admissionState(ctx context.Context, q querier, station string, requireAccount bool, now time.Time) (usage.AdmissionState, error) {
	var state usage.AdmissionState
	var err error
	state.Policy, err = one[usage.ProductionPolicy](q.QueryRowContext(ctx, "SELECT data FROM production_policy WHERE id=1"))
	state.StationID, state.Stage = station, usage.Scope(ctx).Stage
	if err != nil {
		return state, err
	}
	if station == "" && usage.SponsorSpotScope(usage.Scope(ctx)) {
		// Invited sponsor reads require current administrator authority at job
		// admission and again before each retry. Trusted local routes enforce
		// their administrator header before entering this gate.
		if requireAccount && !auth.IsOperator(ctx) {
			principal, ok := auth.FromContext(ctx)
			if !ok || !principal.IsAdmin() {
				return state, usage.Denied("payer_unavailable")
			}
			var allowed bool
			if err := q.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM accounts WHERE id=? AND active=1 AND role='admin')", principal.AccountID).Scan(&allowed); err != nil {
				return state, err
			}
			if !allowed {
				return state, usage.Denied("payer_unavailable")
			}
		}
		state.PayerID, err = productionPayer(ctx, q, "system", requireAccount)
		if err != nil {
			return state, err
		}
		return productionCharges(ctx, q, state, now)
	}
	channel, err := one[domain.Channel](q.QueryRowContext(ctx, "SELECT data FROM channels WHERE id=?", station))
	if errors.Is(err, ErrNotFound) || err == nil && channel.OwnerID == "" {
		return state, usage.Denied("payer_unavailable")
	}
	if err != nil {
		return state, err
	}
	if channel.AgentSessionStation() {
		if err = agentProductionCheck(ctx, q, channel, now); err != nil {
			return state, err
		}
	}
	state.PayerID, err = productionPayer(ctx, q, channel.OwnerID, requireAccount)
	if err != nil {
		return state, err
	}
	if channel.OwnerID != "system" && requireAccount {
		access, err := accountAccess(ctx, q, state.PayerID, now)
		if err != nil {
			return state, err
		}
		if !access.Allows(plans.NewProduction) {
			return state, usage.Denied("plan_required")
		}
	}
	return productionCharges(ctx, q, state, now)
}

func (s *Store) AdmissionState(ctx context.Context, station string, now time.Time, requireAccount bool) (usage.AdmissionState, error) {
	return admissionState(ctx, s.db, station, requireAccount, now)
}

// ReserveAttempt reads payer, policy, charges and rates in the same immediate
// transaction as the durable charge. An insertion error means no dispatch.
func (s *Store) ReserveAttempt(ctx context.Context, operation usage.Operation, attempt int, at time.Time, requireAccount bool, running usage.Running) (usage.Event, error) {
	var event usage.Event
	if operation.StationID == "" && !usage.SponsorSpotScope(operation) || operation.Provider == "" || operation.Model == "" || operation.Namespace == "" || attempt < 1 {
		return event, usage.Denied("payer_unavailable")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return event, err
	}
	defer tx.Rollback()
	if err := checkCreatorGeneration(ctx, tx, operation.StationID, at); err != nil {
		return event, err
	}
	if err := checkStationSuggestion(ctx, tx, operation.StationID, at); err != nil {
		return event, err
	}
	if err := checkStationSuggestionFunding(ctx, tx, operation.StationID, at); err != nil {
		return event, err
	}
	ctx = usage.WithScope(ctx, operation.StationID, operation.ResourceID, operation.Stage)
	state, err := admissionState(ctx, tx, operation.StationID, requireAccount, at)
	if err != nil {
		return event, err
	}
	lease, durableCapacity := usage.AttemptCapacity(ctx)
	if durableCapacity {
		if err = checkJobCapacity(ctx, tx, at); err != nil {
			return event, err
		}
		running, err = liveCapacity(ctx, tx, at)
		if err != nil {
			return event, err
		}
		running = usage.BackgroundRunning(ctx, running, state.PayerID)
	}
	if err = usage.CheckAdmission(state, running, false, at); err != nil {
		return event, err
	}
	settings, err := one[usage.PricingSettings](tx.QueryRowContext(ctx, "SELECT data FROM usage_settings WHERE id=1"))
	if err != nil {
		return event, err
	}
	rate := settings.Rate(operation, at)
	if rate == nil || !rate.Valid() {
		return event, usage.Denied("model_unpriced")
	}
	if operation.RequestTokens == nil || operation.RequestTokens.Output < 1 || operation.RequestTokens.CachedInput != 0 {
		return event, usage.Denied("cost_bound_unavailable")
	}
	bound := usage.CostMicroUSD(operation.RequestTokens, rate)
	if bound == nil {
		return event, usage.Denied("cost_bound_unavailable")
	}
	state.Reservation = *bound
	if err = usage.CheckAdmission(state, running, false, at); err != nil {
		return event, err
	}
	if err = reserveWorkflowAttempt(ctx, tx, operation, at); err != nil {
		return event, err
	}
	start, end := state.Policy.Window(at)
	event = usage.Event{Operation: operation, At: at.UTC(), Attempt: attempt, Outcome: "reserved", Background: usage.IsBackground(ctx), Rate: rate, Admission: &usage.Admission{PayerID: state.PayerID, PolicyVersion: state.Policy.Version, PeriodStart: start, PeriodEnd: end, State: "reserved", ReservedMicroUSD: bound, ChargedMicroUSD: bound}}
	raw, err := json.Marshal(event)
	if err != nil {
		return event, err
	}
	result, err := tx.ExecContext(ctx, "INSERT INTO usage_events(at,station_id,data,admitted,payer_id,settled,charged_microusd) VALUES(?,?,?,1,?,0,?)", event.At.Format(sqlTimeLayout), event.StationID, string(raw), state.PayerID, *bound)
	if err != nil {
		return event, err
	}
	event.ID, err = result.LastInsertId()
	if err != nil {
		return event, err
	}
	if durableCapacity {
		if err = insertCapacity(ctx, tx, lease, "attempt", state.PayerID, operation.StationID, operation.ResourceID, at); err != nil {
			return event, err
		}
	}
	return event, tx.Commit()
}

type AttemptTotals struct {
	Charged         int64          `json:"charged"`
	Settled         int64          `json:"settled"`
	Unresolved      int64          `json:"unresolved"`
	UnknownUsage    int64          `json:"unknown_usage"`
	UnknownCost     int64          `json:"unknown_cost"`
	EstimatedUSD    float64        `json:"estimated_usd"`
	ChargedMicroUSD usage.MicroUSD `json:"charged_microusd"`
	UnknownCharge   int64          `json:"unknown_charge"`
}

func (totals *AttemptTotals) add(event usage.Event) {
	totals.Charged++
	if event.Admission.State == "settled" {
		totals.Settled++
	} else {
		totals.Unresolved++
	}
	if event.Tokens == nil {
		totals.UnknownUsage++
	}
	if event.EstimatedUSD == nil {
		totals.UnknownCost++
	}
	if charge := usage.ChargeMicroUSD(event); charge != nil {
		totals.ChargedMicroUSD += *charge
	} else {
		totals.UnknownCharge++
	}
	totals.EstimatedUSD = totals.ChargedMicroUSD.Dollars()
}

func (totals *AttemptTotals) Merge(other AttemptTotals) {
	totals.Charged += other.Charged
	totals.Settled += other.Settled
	totals.Unresolved += other.Unresolved
	totals.UnknownUsage += other.UnknownUsage
	totals.UnknownCost += other.UnknownCost
	totals.ChargedMicroUSD += other.ChargedMicroUSD
	totals.UnknownCharge += other.UnknownCharge
	totals.EstimatedUSD = totals.ChargedMicroUSD.Dollars()
}

type PayerProduction struct {
	PayerID           string                `json:"payer_id"`
	Allowance         *usage.PayerAllowance `json:"allowance"`
	Totals            AttemptTotals         `json:"totals"`
	RemainingMicroUSD usage.MicroUSD        `json:"remaining_microusd"`
}

type StationProduction struct {
	StationID string           `json:"station_id,omitempty"`
	PayerID   string           `json:"payer_id,omitempty"`
	Totals    AttemptTotals    `json:"totals"`
	Stages    map[string]int64 `json:"stages"`
}

type ProductionReport struct {
	Policy            usage.ProductionPolicy `json:"policy"`
	Totals            AttemptTotals          `json:"totals"`
	RemainingMicroUSD usage.MicroUSD         `json:"remaining_microusd"`
	Payers            []PayerProduction      `json:"payers"`
	Stations          []StationProduction    `json:"stations"`
	Operations        []OperationSpend       `json:"operations"`
	UsageLimits       *WeeklyUsageReport     `json:"usage_limits,omitempty"`
}

// ProductionReport is read-only. No current-policy fields are used to rewrite
// historical reservations, and unknown estimates remain distinct from zero.
func (s *Store) ProductionReport(ctx context.Context) (ProductionReport, error) {
	return s.ProductionReportAt(ctx, time.Now())
}

func (s *Store) ProductionReportAt(ctx context.Context, at time.Time) (ProductionReport, error) {
	var result ProductionReport
	policy, err := s.ProductionPolicy(ctx)
	if err != nil {
		return result, err
	}
	result.Policy, result.Payers, result.Stations = policy, []PayerProduction{}, []StationProduction{}
	result.Operations = operationSpendRows()
	if policy.Limits == nil {
		return result, nil
	}
	payers := map[string]*PayerProduction{}
	type stationPayer struct{ stationID, payerID string }
	stations := map[stationPayer]*StationProduction{}
	if policy.Weekly == nil {
		for _, allowance := range policy.Limits.Payers {
			payers[allowance.PayerID] = &PayerProduction{PayerID: allowance.PayerID, Allowance: &allowance}
		}
	}
	start, end := policy.Window(at)
	events, err := s.UsageEvents(ctx, start, "")
	if err != nil {
		return result, err
	}
	for _, event := range events {
		if event.Admission == nil || !event.At.Before(end) {
			continue
		}
		result.Totals.add(event)
		addOperationSpend(result.Operations, event)
		id := event.Admission.PayerID
		if payers[id] == nil {
			payers[id] = &PayerProduction{PayerID: id}
		}
		payers[id].Totals.add(event)
		key := stationPayer{event.StationID, id}
		if stations[key] == nil {
			stations[key] = &StationProduction{StationID: event.StationID, PayerID: id, Stages: map[string]int64{}}
		}
		stations[key].Totals.add(event)
		stations[key].Stages[event.Stage]++
	}
	if policy.Weekly == nil && policy.Limits.Valid() && result.Totals.UnknownCharge == 0 {
		result.RemainingMicroUSD = max(0, *policy.Limits.BudgetMicroUSD-result.Totals.ChargedMicroUSD)
	}
	for _, payer := range payers {
		if payer.Allowance != nil && payer.Allowance.BudgetMicroUSD != nil && payer.Totals.UnknownCharge == 0 {
			payer.RemainingMicroUSD = max(0, *payer.Allowance.BudgetMicroUSD-payer.Totals.ChargedMicroUSD)
		}
		result.Payers = append(result.Payers, *payer)
	}
	sort.Slice(result.Payers, func(i, j int) bool { return result.Payers[i].PayerID < result.Payers[j].PayerID })
	for _, station := range stations {
		result.Stations = append(result.Stations, *station)
	}
	sort.Slice(result.Stations, func(i, j int) bool {
		a, b := result.Stations[i], result.Stations[j]
		if a.StationID != b.StationID {
			return a.StationID < b.StationID
		}
		return a.PayerID < b.PayerID
	})
	if policy.Weekly != nil {
		weekly, err := s.WeeklyUsage(ctx, policy, at)
		if err != nil {
			return result, err
		}
		result.UsageLimits = &weekly
		if result.Totals.UnknownCharge == 0 {
			result.RemainingMicroUSD = max(0, weekly.TotalMicroUSD-result.Totals.ChargedMicroUSD)
		}
	}

	return result, nil
}
