package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/AntSan813/rill/internal/usage"
)

// Application startup never backfills historical rows. The rare legacy row
// with a known raw charge but no indexed charge retains the same monetary
// treatment through this read-only fallback; truly unknown costs stay unknown.
func historicalAdmissionCharges(ctx context.Context, q querier, state usage.AdmissionState, start, end time.Time) (usage.AdmissionState, error) {
	rows, err := q.QueryContext(ctx, `SELECT station_id,payer_id,data FROM usage_events
WHERE admitted=1 AND charged_microusd IS NULL AND at>=? AND at<?`, start.UTC().Format(sqlTimeLayout), end.UTC().Format(sqlTimeLayout))
	if err != nil {
		return state, err
	}
	defer rows.Close()
	for rows.Next() {
		var station, payer string
		var raw []byte
		var event usage.Event
		if err := rows.Scan(&station, &payer, &raw); err != nil {
			return state, err
		}
		if err := json.Unmarshal(raw, &event); err != nil {
			return state, err
		}
		charge := usage.ChargeMicroUSD(event)
		if charge == nil {
			continue
		}
		state.GlobalUsed += *charge
		state.UnknownCharges--
		if payer == state.PayerID {
			state.PayerUsed += *charge
			state.PayerUnknownCharges--
		}
		shared := usage.SharedStage(event.Stage)
		if station == state.StationID && (state.Policy.Weekly == nil || !shared) {
			state.StationUsed += *charge
			state.StationUnknownCharges--
		}
		if shared {
			state.SharedUsed += *charge
			state.SharedUnknownCharges--
		}
	}
	return state, rows.Err()
}
