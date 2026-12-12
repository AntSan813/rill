package store_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"

	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

func TestApplicationStartupReadsHistoricalChargesWithoutRewritingRows(t *testing.T) {
	for _, weekly := range []bool{false, true} {
		t.Run(map[bool]string{false: "dollar allocations", true: "weekly limits"}[weekly], func(t *testing.T) {
			db, path, _, _ := admissionFixture(t)
			if err := db.EnsureCatalog(context.Background(), nil, 1, admissionAt); err != nil {
				t.Fatal(err)
			}
			if weekly {
				weeklyPolicy(t, db, 1_000_000, 1_000_000)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			ledger, err := sql.Open("sqlite3", path)
			if err != nil {
				t.Fatal(err)
			}
			defer ledger.Close()
			normalCost, sharedCost := .05, .02
			normal := usage.Event{Operation: operation("flagship"), At: admissionAt, EstimatedUSD: &normalCost, Admission: &usage.Admission{PayerID: "platform", State: "settled"}}
			shared := normal
			shared.Stage, shared.EstimatedUSD = "story_judge", &sharedCost
			unknown := normal
			unknown.EstimatedUSD = nil
			before := map[int64]string{}
			for _, event := range []usage.Event{normal, shared, unknown} {
				raw, err := json.Marshal(event)
				if err != nil {
					t.Fatal(err)
				}
				result, err := ledger.Exec("INSERT INTO usage_events(at,station_id,data,admitted,payer_id,settled) VALUES(?,?,?,1,'platform',1)", admissionAt.Format("2006-01-02T15:04:05.000000000Z07:00"), event.StationID, string(raw))
				if err != nil {
					t.Fatal(err)
				}
				id, err := result.LastInsertId()
				if err != nil {
					t.Fatal(err)
				}
				before[id] = string(raw)
			}
			app, err := store.OpenApplication(path)
			if err != nil {
				t.Fatal(err)
			}
			defer app.Close()
			state, err := app.AdmissionState(context.Background(), "flagship", admissionAt, true)
			stationUsed := usage.MicroUSD(70_000)
			if weekly {
				stationUsed = 50_000
			}
			if err != nil || state.GlobalUsed != 70_000 || state.PayerUsed != 70_000 || state.StationUsed != stationUsed || state.SharedUsed != 20_000 || state.UnknownCharges != 1 || state.PayerUnknownCharges != 1 || state.StationUnknownCharges != 1 || state.SharedUnknownCharges != 0 {
				t.Fatalf("read-only startup changed admission charges: %+v, %v", state, err)
			}
			_, err = app.ReserveAttempt(context.Background(), operation("flagship"), 1, admissionAt, true, usage.Running{})
			requireBlocked(t, err, "production_cost_unknown")
			for id, want := range before {
				var raw string
				var charge sql.NullInt64
				if err := ledger.QueryRow("SELECT data,charged_microusd FROM usage_events WHERE id=?", id).Scan(&raw, &charge); err != nil {
					t.Fatal(err)
				}
				if raw != want || charge.Valid {
					t.Fatal("application startup or admission rewrote historical JSON or NULL charge")
				}
			}
		})
	}
}
