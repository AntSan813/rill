package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/AntSan813/rill/internal/usage"
)

func (s *Store) ensureUsageSettings(ctx context.Context, at time.Time) error {
	raw, err := json.Marshal(usage.PricingSettings{Version: 1, TrackingStartedAt: at, Rates: []usage.Rate{}})
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, "INSERT INTO usage_settings(id,version,data) VALUES(1,1,?) ON CONFLICT(id) DO NOTHING", string(raw))
	return err
}

func (s *Store) PricingSettings(ctx context.Context) (usage.PricingSettings, error) {
	return one[usage.PricingSettings](s.db.QueryRowContext(ctx, "SELECT data FROM usage_settings WHERE id=1"))
}

func (s *Store) SavePricing(ctx context.Context, value usage.PricingSettings, expected int) (usage.PricingSettings, error) {
	return savePricing(ctx, s.db, value, expected)
}

func savePricing(ctx context.Context, writer executor, value usage.PricingSettings, expected int) (usage.PricingSettings, error) {
	value.Version = expected + 1
	raw, err := json.Marshal(value)
	if err != nil {
		return value, err
	}
	result, err := writer.ExecContext(ctx, "UPDATE usage_settings SET version=?,data=? WHERE id=1 AND version=?", value.Version, string(raw), expected)
	if err != nil {
		return value, err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return value, err
	}
	if changed != 1 {
		return value, ErrConflict
	}
	return value, nil
}

func (s *Store) RecordUsage(ctx context.Context, event usage.Event) (err error) {
	defer func() {
		if err != nil {
			s.usageFailures.Add(1)
		}
	}()
	if event.ID > 0 || event.Admission != nil {
		return s.settleUsage(ctx, event)
	}
	event.Background = usage.IsBackground(ctx)
	settings, err := s.PricingSettings(ctx)
	if err != nil {
		return err
	}
	event.Rate = settings.Rate(event.Operation, event.At)
	event.EstimatedUSD = usage.Estimate(event.Tokens, event.Rate)
	raw, err := json.Marshal(event)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, "INSERT INTO usage_events(at,station_id,data) VALUES(?,?,?)", event.At.UTC().Format(sqlTimeLayout), event.StationID, string(raw))
	return err
}

// Only response observations settle a reserved row. Its payer, time, rate and
// allowance charge were fixed before dispatch and cannot be changed by a late
// response or retrying the recorder. No settlement inserts a second attempt.
func (s *Store) settleUsage(ctx context.Context, event usage.Event) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var raw []byte
	var settled bool
	err = tx.QueryRowContext(ctx, "SELECT data,settled FROM usage_events WHERE id=? AND admitted=1", event.ID).Scan(&raw, &settled)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil || settled {
		return err
	}
	var reserved usage.Event
	if err := json.Unmarshal(raw, &reserved); err != nil {
		return err
	}
	event.Operation, event.At, event.Attempt, event.Rate, event.Admission = reserved.Operation, reserved.At, reserved.Attempt, reserved.Rate, reserved.Admission
	// Promotion affects subsequent attempts, never the attribution of an
	// attempt that was already reserved as background work.
	event.Background = reserved.Background
	event.Admission.State = "settled"
	event.EstimatedUSD = usage.Estimate(event.Tokens, event.Rate)
	if cost := usage.CostMicroUSD(event.Tokens, event.Rate); cost != nil {
		event.Admission.ChargedMicroUSD = cost
	} else if event.Tokens == nil && !event.UsageReported && event.Outcome == "http_error" && event.HTTPStatus >= 400 && event.HTTPStatus <= 599 {
		zero := usage.MicroUSD(0)
		event.Admission.ChargedMicroUSD = &zero
		cost := 0.0
		event.EstimatedUSD = &cost
	}
	raw, err = json.Marshal(event)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE usage_events SET data=?,settled=1,charged_microusd=? WHERE id=? AND admitted=1 AND settled=0", string(raw), event.Admission.ChargedMicroUSD, event.ID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) UsageFailures() int64 { return s.usageFailures.Load() }

func (s *Store) UsageEvents(ctx context.Context, from time.Time, station string) ([]usage.Event, error) {
	query := "SELECT id,data FROM usage_events WHERE at>=?"
	args := []any{from.UTC().Format(sqlTimeLayout)}
	if station != "" {
		query += " AND station_id=?"
		args = append(args, station)
	}
	rows, err := s.db.QueryContext(ctx, query+" ORDER BY at DESC,id DESC", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := []usage.Event{}
	for rows.Next() {
		var event usage.Event
		var raw []byte
		if err := rows.Scan(&event.ID, &raw); err != nil {
			return nil, err
		}
		id := event.ID
		if err := json.Unmarshal(raw, &event); err != nil {
			return nil, err
		}
		event.ID = id
		events = append(events, event)
	}
	return events, rows.Err()
}
