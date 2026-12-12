package usage

import (
	"strings"
	"time"
	_ "time/tzdata"
)

// Weekly limits extend the existing policy; nil retains exact legacy admission.
type WeeklyLimits struct {
	Timezone               string               `json:"timezone"`
	PendingTimezone        string               `json:"pending_timezone,omitempty"`
	TimezoneEffectiveAt    *time.Time           `json:"timezone_effective_at,omitempty"`
	PeriodStartFloor       *time.Time           `json:"period_start_floor,omitempty"`
	DefaultStationMicroUSD MicroUSD             `json:"default_station_microusd"`
	SharedMicroUSD         MicroUSD             `json:"shared_microusd"`
	Stations               []WeeklyStationLimit `json:"stations"`
}

type WeeklyStationLimit struct {
	StationID     string    `json:"station_id"`
	AdminMicroUSD MicroUSD  `json:"admin_microusd"`
	OwnerMicroUSD *MicroUSD `json:"owner_microusd,omitempty"`
}

func (w WeeklyLimits) Zone() string {
	if w.Timezone == "" {
		return "UTC"
	}
	return w.Timezone
}
func (w WeeklyLimits) Valid() bool {
	if w.Zone() == "Local" {
		return false
	}
	if _, err := time.LoadLocation(w.Zone()); err != nil {
		return false
	}
	if w.PendingTimezone != "" {
		if w.PendingTimezone == "Local" || w.TimezoneEffectiveAt == nil || w.TimezoneEffectiveAt.IsZero() {
			return false
		}
		if _, err := time.LoadLocation(w.PendingTimezone); err != nil {
			return false
		}
	} else if w.TimezoneEffectiveAt != nil {
		return false
	}
	validMoney := func(n MicroUSD) bool { return n >= 0 && n <= MaxMicroUSD }
	if !validMoney(w.DefaultStationMicroUSD) || !validMoney(w.SharedMicroUSD) {
		return false
	}
	seen := map[string]bool{}
	for _, station := range w.Stations {
		if station.StationID == "" || len(station.StationID) > 160 || strings.TrimSpace(station.StationID) != station.StationID || seen[station.StationID] || !validMoney(station.AdminMicroUSD) || station.OwnerMicroUSD != nil && !validMoney(*station.OwnerMicroUSD) {
			return false
		}
		seen[station.StationID] = true
	}
	return true
}

func (w WeeklyLimits) Station(id string) WeeklyStationLimit {
	for _, station := range w.Stations {
		if station.StationID == id {
			return station
		}
	}
	return WeeklyStationLimit{StationID: id, AdminMicroUSD: w.DefaultStationMicroUSD}
}
func (w WeeklyLimits) Effective(id string) MicroUSD {
	station := w.Station(id)
	limit := station.AdminMicroUSD
	if station.OwnerMicroUSD != nil {
		limit = min(limit, *station.OwnerMicroUSD)
	}
	return limit
}

func (w WeeklyLimits) ZoneAt(at time.Time) string {
	if w.PendingTimezone != "" && w.TimezoneEffectiveAt != nil && !at.Before(*w.TimezoneEffectiveAt) {
		return w.PendingTimezone
	}
	return w.Zone()
}

func (w WeeklyLimits) RequestedZone() string {
	if w.PendingTimezone != "" {
		return w.PendingTimezone
	}
	return w.Zone()
}

func (w WeeklyLimits) PendingChange(at time.Time) (string, *time.Time) {
	if w.PendingTimezone != "" && w.TimezoneEffectiveAt != nil && at.Before(*w.TimezoneEffectiveAt) {
		return w.PendingTimezone, w.TimezoneEffectiveAt
	}
	return "", nil
}

func (w WeeklyLimits) ChangeTimezone(zone string, at time.Time) WeeklyLimits {
	start, reset := w.Window(at)
	active := w.ZoneAt(at)
	w.Timezone, w.PendingTimezone, w.TimezoneEffectiveAt = active, "", nil
	// Retain the transition's clipped start when another setting is saved before
	// the new zone's first Monday; otherwise old charges can re-enter the window.
	w.PeriodStartFloor = &start
	if zone != active {
		w.PendingTimezone, w.TimezoneEffectiveAt = zone, &reset
	}
	return w
}

func (w WeeklyLimits) Window(at time.Time) (time.Time, time.Time) {
	zone, err := time.LoadLocation(w.ZoneAt(at))
	if err != nil {
		return time.Time{}, time.Time{}
	}
	local := at.In(zone)
	midnight := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, zone)
	start := midnight.AddDate(0, 0, -(int(local.Weekday())+6)%7)
	// Calendar arithmetic keeps both boundaries at local midnight through DST.
	end := start.AddDate(0, 0, 7).UTC()
	start = start.UTC()
	if w.PeriodStartFloor != nil && !at.Before(*w.PeriodStartFloor) && start.Before(*w.PeriodStartFloor) {
		start = *w.PeriodStartFloor
	}
	if w.TimezoneEffectiveAt != nil && !at.Before(*w.TimezoneEffectiveAt) && start.Before(*w.TimezoneEffectiveAt) {
		start = *w.TimezoneEffectiveAt
	}
	return start, end
}
func (policy ProductionPolicy) Window(at time.Time) (time.Time, time.Time) {
	if policy.Weekly != nil {
		return policy.Weekly.Window(at)
	}
	if policy.Limits != nil {
		return policy.Limits.PeriodStart, policy.Limits.PeriodEnd
	}
	return time.Time{}, time.Time{}
}
func (policy ProductionPolicy) Configured() bool {
	if policy.Weekly != nil {
		return policy.Weekly.Valid() && policy.Limits != nil && policy.Limits.ConcurrencyValid()
	}
	return policy.Limits != nil && policy.Limits.Valid() && policy.RestrictionsValid()
}

// Aliases include historical tasks and the current role labels. Unrecognised
// work stays station-scoped, so adding a task cannot silently spend Shared.
func SharedStages() []string {
	return []string{"matcher", "story_matching", "judge", "story_judge", "grouping", "story_frame", "story_frame_review", "sponsor_spot"}
}
func SharedStage(stage string) bool {
	for _, shared := range SharedStages() {
		if stage == shared {
			return true
		}
	}
	return false
}
