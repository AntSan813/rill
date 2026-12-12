package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/usage"
)

func setWeeklyStation(w *usage.WeeklyLimits, station usage.WeeklyStationLimit) {
	for i := range w.Stations {
		if w.Stations[i].StationID == station.StationID {
			w.Stations[i] = station
			return
		}
	}
	w.Stations = append(w.Stations, station)
}

func saveWeeklyLimits(ctx context.Context, q querier, policy *usage.ProductionPolicy, proposed usage.WeeklyLimits, at time.Time) error {
	if !proposed.Valid() {
		return ErrInvalidProductionBudget
	}
	requestedZone := proposed.Zone()
	if policy.Weekly != nil && proposed.Timezone == policy.Weekly.Timezone && proposed.PendingTimezone == policy.Weekly.PendingTimezone {
		requestedZone = proposed.RequestedZone()
	}
	proposed.Timezone = proposed.Zone()
	proposed.PendingTimezone, proposed.TimezoneEffectiveAt, proposed.PeriodStartFloor = "", nil, nil
	if policy.Weekly != nil {
		clock := policy.Weekly.ChangeTimezone(requestedZone, at)
		proposed.Timezone, proposed.PendingTimezone = clock.Timezone, clock.PendingTimezone
		proposed.TimezoneEffectiveAt, proposed.PeriodStartFloor = clock.TimezoneEffectiveAt, clock.PeriodStartFloor
	}
	channels, err := many[domain.Channel](ctx, q, "SELECT data FROM channels")
	if err != nil {
		return err
	}
	known := map[string]bool{}
	for _, channel := range channels {
		known[channel.ID] = true
	}
	for _, station := range proposed.Stations {
		if !known[station.StationID] {
			return ErrNotFound
		}
	}
	// Owner choices survive administrator edits; changing the default only affects
	// future stations. Pin existing defaults before replacing that setting.
	mapped := append([]domain.Channel{}, channels...)
	for i, channel := range mapped {
		if channel.OwnerID != "system" {
			payer, err := productionPayer(ctx, q, channel.OwnerID, false)
			if err == nil {
				mapped[i].OwnerID = payer
			}
		}
	}
	prefill := weeklyPrefill(*policy, mapped)
	for _, channel := range channels {
		old := prefill.Station(channel.ID)
		if policy.Weekly != nil {
			old = policy.Weekly.Station(channel.ID)
		}
		for _, station := range proposed.Stations {
			if station.StationID == channel.ID {
				old.AdminMicroUSD = station.AdminMicroUSD
				break
			}
		}
		setWeeklyStation(&proposed, old)
	}
	if !proposed.Valid() {
		return ErrInvalidProductionBudget
	}
	// Keep legacy fields for older binaries to parse, but no longer enforce their
	// monetary ceilings. New stores still need the existing concurrency settings.
	if policy.Limits == nil {
		policy.Limits = &usage.ProductionLimits{ConcurrentAttempts: 1, ConcurrentJobs: 1}
	}
	policy.Weekly = &proposed
	return nil
}

func pinNewStationLimit(ctx context.Context, q *sql.Tx, id string) error {
	policy, err := one[usage.ProductionPolicy](q.QueryRowContext(ctx, "SELECT data FROM production_policy WHERE id=1"))
	if err != nil || policy.Weekly == nil {
		return err
	}
	setWeeklyStation(policy.Weekly, usage.WeeklyStationLimit{StationID: id, AdminMicroUSD: policy.Weekly.DefaultStationMicroUSD})
	policy.Version++
	raw, err := json.Marshal(policy)
	if err != nil {
		return err
	}
	_, err = q.ExecContext(ctx, "UPDATE production_policy SET version=?,data=? WHERE id=1", policy.Version, string(raw))
	return err
}

// The migration is a conservative allocation of today's overall limit across
// stations and Shared; it is a preview until an administrator explicitly saves.
func weeklyPrefill(policy usage.ProductionPolicy, channels []domain.Channel) usage.WeeklyLimits {
	w := usage.WeeklyLimits{Timezone: "UTC", Stations: []usage.WeeklyStationLimit{}}
	if policy.Limits == nil || policy.Limits.BudgetMicroUSD == nil {
		return w
	}
	overall := *policy.Limits.BudgetMicroUSD
	w.DefaultStationMicroUSD = overall / usage.MicroUSD(len(channels)+1)
	w.SharedMicroUSD = overall
	for _, channel := range channels {
		limit := w.DefaultStationMicroUSD
		payer := "platform"
		// Resolve the saved payer separately below; absent explicit legacy funding is
		// not presented as new owner funding during migration.
		if channel.OwnerID != "system" {
			payer = channel.OwnerID
		}
		allowance, exists := policy.Allowance(payer)
		if !exists {
			limit = 0
		} else if allowance.BudgetMicroUSD != nil {
			limit = min(limit, *allowance.BudgetMicroUSD)
		}
		if cap := policy.OwnerCap(payer); cap != nil {
			limit = min(limit, *cap)
		}
		station := usage.WeeklyStationLimit{StationID: channel.ID, AdminMicroUSD: limit, OwnerMicroUSD: policy.StationCap(channel.ID)}
		w.Stations = append(w.Stations, station)
		w.SharedMicroUSD -= w.Effective(channel.ID)
	}
	return w
}

type WeeklyUsageStation struct {
	StationID         string          `json:"station_id"`
	Name              string          `json:"name"`
	Owner             string          `json:"owner"`
	AdminMicroUSD     usage.MicroUSD  `json:"admin_microusd"`
	OwnerMicroUSD     *usage.MicroUSD `json:"owner_microusd,omitempty"`
	EffectiveMicroUSD usage.MicroUSD  `json:"effective_microusd"`
	SpentMicroUSD     usage.MicroUSD  `json:"spent_microusd"`
	UnknownCharge     int64           `json:"unknown_charge"`
}
type WeeklyUsageShared struct {
	LimitMicroUSD usage.MicroUSD `json:"limit_microusd"`
	SpentMicroUSD usage.MicroUSD `json:"spent_microusd"`
	UnknownCharge int64          `json:"unknown_charge"`
}
type WeeklyUsageReport struct {
	Configured             bool                 `json:"configured"`
	Timezone               string               `json:"timezone"`
	PendingTimezone        string               `json:"pending_timezone,omitempty"`
	TimezoneEffectiveAt    *time.Time           `json:"timezone_effective_at,omitempty"`
	PeriodStart            time.Time            `json:"period_start"`
	PeriodEnd              time.Time            `json:"period_end"`
	TotalMicroUSD          usage.MicroUSD       `json:"total_microusd"`
	SpentMicroUSD          usage.MicroUSD       `json:"spent_microusd"`
	UnknownCharge          int64                `json:"unknown_charge"`
	DefaultStationMicroUSD usage.MicroUSD       `json:"default_station_microusd"`
	Stations               []WeeklyUsageStation `json:"stations"`
	Shared                 WeeklyUsageShared    `json:"shared"`
}

func (s *Store) WeeklyUsage(ctx context.Context, policy usage.ProductionPolicy, at time.Time) (WeeklyUsageReport, error) {
	result := WeeklyUsageReport{Configured: policy.Weekly != nil, Stations: []WeeklyUsageStation{}}
	channels, err := s.Channels(ctx)
	if err != nil {
		return result, err
	}
	// Prefill uses persisted account attribution without exposing payer controls.
	mapped := append([]domain.Channel{}, channels...)
	owners := map[string]string{}
	for i, channel := range channels {
		payer, err := productionPayer(ctx, s.db, channel.OwnerID, false)
		if err != nil {
			payer = channel.OwnerID
		}
		if channel.OwnerID != "system" {
			mapped[i].OwnerID = payer
		}
		label := "Rill"
		if channel.OwnerID != "system" {
			label = "Station owner"
			var handle string
			if err := s.db.QueryRowContext(ctx, "SELECT handle FROM accounts WHERE listener_id=?", channel.OwnerID).Scan(&handle); err == nil && handle != "" {
				label = handle
			}
		}
		owners[channel.ID] = label
	}
	weekly := weeklyPrefill(policy, mapped)
	if policy.Weekly != nil {
		weekly = *policy.Weekly
	}
	result.Timezone, result.DefaultStationMicroUSD = weekly.ZoneAt(at), weekly.DefaultStationMicroUSD
	result.PendingTimezone, result.TimezoneEffectiveAt = weekly.PendingChange(at)
	result.PeriodStart, result.PeriodEnd = weekly.Window(at)
	result.Shared.LimitMicroUSD = weekly.SharedMicroUSD
	result.TotalMicroUSD = weekly.SharedMicroUSD
	byID := map[string]int{}
	for _, channel := range channels {
		station := weekly.Station(channel.ID)
		effective := weekly.Effective(channel.ID)
		if effective > usage.MaxMicroUSD-result.TotalMicroUSD {
			return result, fmt.Errorf("weekly total exceeds supported money range")
		}
		result.TotalMicroUSD += effective
		byID[channel.ID] = len(result.Stations)
		result.Stations = append(result.Stations, WeeklyUsageStation{StationID: channel.ID, Name: channel.Name, Owner: owners[channel.ID], AdminMicroUSD: station.AdminMicroUSD, OwnerMicroUSD: station.OwnerMicroUSD, EffectiveMicroUSD: effective})
	}
	events, err := s.UsageEvents(ctx, result.PeriodStart, "")
	if err != nil {
		return result, err
	}
	for _, event := range events {
		if event.Admission == nil || !event.At.Before(result.PeriodEnd) {
			continue
		}
		charge := usage.ChargeMicroUSD(event)
		if charge == nil {
			result.UnknownCharge++
		} else {
			result.SpentMicroUSD += *charge
		}
		if usage.SharedStage(event.Stage) {
			if charge == nil {
				result.Shared.UnknownCharge++
			} else {
				result.Shared.SpentMicroUSD += *charge
			}
		} else if index, ok := byID[event.StationID]; ok {
			if charge == nil {
				result.Stations[index].UnknownCharge++
			} else {
				result.Stations[index].SpentMicroUSD += *charge
			}
		}
	}
	return result, nil
}
