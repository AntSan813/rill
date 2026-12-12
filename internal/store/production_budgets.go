package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/usage"
)

var ErrProductionBudgetAccess = errors.New("usage limit is not editable")
var ErrInvalidProductionBudget = errors.New("Usage limit must be a supported nonnegative amount within the administrator maximum, or null to inherit it.")

// One writer owns funding, Stop and scoped restrictions. Immediate transactions
// serialize edits with the same policy read used by durable attempt admission.
func (s *Store) mutateProductionPolicy(ctx context.Context, expected int, change func(querier, *usage.ProductionPolicy) error) (usage.ProductionPolicy, error) {
	var policy usage.ProductionPolicy
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return policy, err
	}
	defer tx.Rollback()
	policy, err = one[usage.ProductionPolicy](tx.QueryRowContext(ctx, "SELECT data FROM production_policy WHERE id=1"))
	if err != nil {
		return policy, err
	}
	before, _ := json.Marshal(policy.Limits)
	if err = change(tx, &policy); err != nil {
		return policy, err
	}
	if expected < 1 || policy.Version != expected {
		return policy, ErrConflict
	}
	after, _ := json.Marshal(policy.Limits)
	if policy.Weekly != nil && !policy.Configured() || policy.Weekly == nil && (policy.Limits != nil && !policy.Limits.Valid() && (!policy.Stopped || string(before) != string(after)) || !policy.RestrictionsValid() && !policy.Stopped) {
		return policy, usage.Denied("production_unconfigured")
	}
	policy.Version = expected + 1
	if policy.Limits != nil {
		policy.Limits.PeriodStart = policy.Limits.PeriodStart.UTC()
		policy.Limits.PeriodEnd = policy.Limits.PeriodEnd.UTC()
	}
	raw, err := json.Marshal(policy)
	if err != nil {
		return policy, err
	}
	result, err := tx.ExecContext(ctx, "UPDATE production_policy SET version=?,data=? WHERE id=1 AND version=?", policy.Version, string(raw), expected)
	if err != nil {
		return policy, err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return policy, err
	}
	if changed != 1 {
		return policy, ErrConflict
	}
	return policy, tx.Commit()
}

func productionPayer(ctx context.Context, q querier, owner string, requireAccount bool) (string, error) {
	if owner == "system" {
		return "platform", nil
	}
	if owner == "" {
		return "", usage.Denied("payer_unavailable")
	}
	var account string
	var active bool
	err := q.QueryRowContext(ctx, "SELECT id,active FROM accounts WHERE listener_id=?", owner).Scan(&account, &active)
	if errors.Is(err, sql.ErrNoRows) && !requireAccount {
		return "local:" + owner, nil
	}
	if errors.Is(err, sql.ErrNoRows) || err == nil && !active {
		return "", usage.Denied("payer_unavailable")
	}
	return account, err
}

func budgetActor(ctx context.Context, q querier, actor string, requireAccount, localAdmin bool) (string, bool, error) {
	if actor == "" || actor == "system" {
		return "", false, auth.ErrUnauthorized
	}
	payer, err := productionPayer(ctx, q, actor, requireAccount)
	if err != nil {
		return "", false, err
	}
	if !requireAccount {
		return payer, localAdmin, nil
	}
	if principal, ok := auth.FromContext(ctx); ok && principal.AccountID != payer {
		return "", false, auth.ErrUnauthorized
	}
	var role string
	err = q.QueryRowContext(ctx, "SELECT role FROM accounts WHERE id=? AND active=1", payer).Scan(&role)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, auth.ErrUnauthorized
	}
	return payer, role == "admin", err
}

func productionCharges(ctx context.Context, q querier, state usage.AdmissionState, at time.Time) (usage.AdmissionState, error) {
	start, end := state.Policy.Window(at)
	if start.IsZero() {
		return state, nil
	}
	shared := "coalesce(json_extract(data,'$.stage'),'') IN ('" + strings.Join(usage.SharedStages(), "','") + "')"
	stationFilter := "station_id=?"
	if state.Policy.Weekly != nil {
		stationFilter += " AND NOT (" + shared + ")"
	}
	err := q.QueryRowContext(ctx, `SELECT coalesce(sum(charged_microusd),0),
coalesce(sum(CASE WHEN payer_id=? THEN charged_microusd ELSE 0 END),0),
coalesce(sum(CASE WHEN `+stationFilter+` THEN charged_microusd ELSE 0 END),0),
count(*)-count(charged_microusd),
coalesce(sum(CASE WHEN payer_id=? AND charged_microusd IS NULL THEN 1 ELSE 0 END),0),
coalesce(sum(CASE WHEN `+stationFilter+` AND charged_microusd IS NULL THEN 1 ELSE 0 END),0),
coalesce(sum(CASE WHEN `+shared+` THEN charged_microusd ELSE 0 END),0),
coalesce(sum(CASE WHEN `+shared+` AND charged_microusd IS NULL THEN 1 ELSE 0 END),0)
FROM usage_events WHERE admitted=1 AND at>=? AND at<?`, state.PayerID, state.StationID, state.PayerID, state.StationID, start.UTC().Format(sqlTimeLayout), end.UTC().Format(sqlTimeLayout)).Scan(&state.GlobalUsed, &state.PayerUsed, &state.StationUsed, &state.UnknownCharges, &state.PayerUnknownCharges, &state.StationUnknownCharges, &state.SharedUsed, &state.SharedUnknownCharges)
	if err == nil && state.UnknownCharges > 0 {
		return historicalAdmissionCharges(ctx, q, state, start, end)
	}
	return state, err
}

// Budget reads and edits do not require a production grant and do not admit work.
func (s *Store) OwnerProductionBudget(ctx context.Context, actor string, requireAccount bool) (usage.AdmissionState, error) {
	var state usage.AdmissionState
	payer, _, err := budgetActor(ctx, s.db, actor, requireAccount, false)
	if err != nil {
		return state, err
	}
	state.Policy, err = s.ProductionPolicy(ctx)
	if err != nil {
		return state, err
	}
	state.PayerID = payer
	return productionCharges(ctx, s.db, state, time.Now())
}

func (s *Store) StationProductionBudget(ctx context.Context, station string, requireAccount bool) (usage.AdmissionState, error) {
	return s.StationProductionBudgetAt(ctx, station, requireAccount, time.Now())
}
func (s *Store) StationProductionBudgetAt(ctx context.Context, station string, requireAccount bool, at time.Time) (usage.AdmissionState, error) {
	var state usage.AdmissionState
	channel, err := s.Channel(ctx, station)
	if err != nil {
		return state, err
	}
	state.Policy, err = s.ProductionPolicy(ctx)
	if err != nil {
		return state, err
	}
	state.StationID = station
	state.PayerID, err = productionPayer(ctx, s.db, channel.OwnerID, requireAccount)
	if err != nil {
		return state, err
	}
	return productionCharges(ctx, s.db, state, at)
}

func validBudget(budget *usage.MicroUSD) bool {
	return budget == nil || *budget >= 0 && *budget <= usage.MaxMicroUSD
}

func (s *Store) SaveOwnerProductionBudget(ctx context.Context, actor string, requireAccount bool, expected int, budget *usage.MicroUSD) (usage.ProductionPolicy, error) {
	return s.mutateProductionPolicy(ctx, expected, func(q querier, policy *usage.ProductionPolicy) error {
		if policy.Weekly != nil {
			return ErrProductionBudgetAccess
		}
		payer, _, err := budgetActor(ctx, q, actor, requireAccount, false)
		if err != nil {
			return err
		}
		if !validBudget(budget) {
			return ErrInvalidProductionBudget
		}
		caps := make([]usage.OwnerBudgetCap, 0, len(policy.OwnerCaps)+1)
		for _, cap := range policy.OwnerCaps {
			if cap.PayerID != payer {
				caps = append(caps, cap)
			}
		}
		if budget != nil {
			caps = append(caps, usage.OwnerBudgetCap{PayerID: payer, BudgetMicroUSD: budget})
		}
		policy.OwnerCaps = caps
		return nil
	})
}

func (s *Store) SaveStationProductionBudget(ctx context.Context, station, actor string, requireAccount, localAdmin bool, expected int, budget *usage.MicroUSD) (usage.ProductionPolicy, error) {
	return s.mutateProductionPolicy(ctx, expected, func(q querier, policy *usage.ProductionPolicy) error {
		operator := auth.IsOperator(ctx) && actor == auth.OperatorID
		admin := operator
		if !operator {
			var err error
			_, admin, err = budgetActor(ctx, q, actor, requireAccount, localAdmin)
			if err != nil {
				return err
			}
		}
		channel, err := one[domain.Channel](q.QueryRowContext(ctx, "SELECT data FROM channels WHERE id=?", station))
		if err != nil {
			return err
		}
		channel = stationDefaults(channel)
		if operator {
			// Audit identity is not ownership of a colliding legacy listener.
			actor = ""
		}
		if channel.HiddenFrom(actor) {
			return ErrNotFound
		}
		if !admin && (channel.OwnerID == "system" || channel.OwnerID != actor) {
			return ErrProductionBudgetAccess
		}
		if !validBudget(budget) {
			return ErrInvalidProductionBudget
		}
		if policy.Weekly != nil {
			limit := policy.Weekly.Station(station)
			ownerEdit := channel.OwnerID == actor || !admin
			if ownerEdit && budget != nil && *budget > limit.AdminMicroUSD {
				return ErrInvalidProductionBudget
			}
			if !ownerEdit {
				if budget == nil {
					limit.AdminMicroUSD = policy.Weekly.DefaultStationMicroUSD
				} else {
					limit.AdminMicroUSD = *budget
				}
			} else {
				limit.OwnerMicroUSD = budget
			}
			setWeeklyStation(policy.Weekly, limit)
			return nil
		}
		caps := make([]usage.StationBudgetCap, 0, len(policy.StationCaps)+1)
		for _, cap := range policy.StationCaps {
			if cap.StationID != station {
				caps = append(caps, cap)
			}
		}
		if budget != nil {
			caps = append(caps, usage.StationBudgetCap{StationID: station, BudgetMicroUSD: budget})
		}
		policy.StationCaps = caps
		return nil
	})
}
