package audio

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

func TestReceiptOwnedTaskCleansUpWhenRecordingClaimAcquisitionFails(t *testing.T) {
	for _, kind := range []string{"creator", "setup"} {
		t.Run(kind, func(t *testing.T) {
			ctx, at := context.Background(), time.Now().UTC()
			path := filepath.Join(t.TempDir(), "task.sqlite")
			db, err := store.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			raw, err := sql.Open("sqlite3", path)
			if err != nil {
				t.Fatal(err)
			}
			defer raw.Close()
			station, err := db.EnsureChannel(ctx, domain.DefaultChannel())
			if err != nil {
				t.Fatal(err)
			}
			budget := usage.MicroUSD(1_000_000)
			limits := &usage.ProductionLimits{PeriodStart: at.Add(-time.Hour), PeriodEnd: at.Add(time.Hour), BudgetMicroUSD: &budget, ConcurrentJobs: 1, ConcurrentAttempts: 1, Payers: []usage.PayerAllowance{{PayerID: "platform", BudgetMicroUSD: &budget, ConcurrentJobs: 1, ConcurrentAttempts: 1}}}
			if _, err := db.SaveProductionPolicy(ctx, usage.ProductionPolicy{Limits: limits}, 1); err != nil {
				t.Fatal(err)
			}
			const receiptID = "exact-task"
			gate := &usage.Gate{Repository: db}
			work, release, err := gate.BeginJob(usage.WithScope(ctx, station.ID, receiptID, kind))
			if err != nil {
				t.Fatal(err)
			}
			defer release()

			// Match the receipt/capacity ordering of the creator/setup handlers.
			// The failure only affects redundant recording-claim acquisition;
			// the original receipt can still record a failure and release its slot.
			data, err := json.Marshal(map[string]string{"id": receiptID, "station_id": station.ID, "status": "running"})
			if err != nil {
				t.Fatal(err)
			}
			table := "creator_draft_generations"
			insert := `INSERT INTO creator_draft_generations(id,station_id,owner_id,account_id,credential_version,request_id,payload_hash,data,channel_data,document_data)
VALUES(?,?,'owner','account',1,?,'hash',?,'{}','{}')`
			if kind == "setup" {
				table = "station_setup_suggestions"
				insert = `INSERT INTO station_setup_suggestions(id,station_id,request_id,payload_hash,data,input_data) VALUES(?,?,?,'hash',?,'{}')`
			}
			if _, err := raw.Exec(insert, receiptID, station.ID, receiptID, data); err != nil {
				t.Fatal(err)
			}
			if _, err := raw.Exec(`CREATE TRIGGER reject_recording_claim BEFORE INSERT ON work_claims BEGIN SELECT RAISE(FAIL,'fixture acquisition failure'); END`); err != nil {
				t.Fatal(err)
			}
			if _, _, err := db.AcquireWorkClaim(ctx, "probe", "blue", "generation", at, at, RecordingClaimTTL); err == nil || !strings.Contains(err.Error(), "fixture acquisition failure") {
				t.Fatal("recording claim failure fixture did not fail acquisition", err)
			}
			if err := db.RecoverCreatorGenerations(ctx, at); err != nil {
				t.Fatal(err)
			}
			if err := db.RecoverStationSuggestions(ctx, at); err != nil {
				t.Fatal(err)
			}
			var status string
			if err := raw.QueryRow("SELECT json_extract(data,'$.status') FROM "+table+" WHERE id=?", receiptID).Scan(&status); err != nil || status != "running" {
				t.Fatal("recovery failed to preserve the admitted active receipt", status, err)
			}

			manager := &Manager{Claims: db, Admission: gate}
			failure := domain.CreatorGenerationError{Code: "generation_failed", Message: "Local fixture preparation failed."}
			if err := manager.StartTask(work, receiptID, func(context.Context) error {
				defer release()
				if kind == "creator" {
					return db.FailCreatorGeneration(ctx, station.ID, receiptID, failure, at)
				}
				return db.FailStationSuggestion(ctx, station.ID, receiptID, failure, at)
			}); err != nil {
				t.Fatal("receipt-owned task was not accepted", err)
			}
			drain, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			if err := manager.Wait(drain); err != nil {
				t.Fatal(err)
			}
			if err := raw.QueryRow("SELECT json_extract(data,'$.status') FROM "+table+" WHERE id=?", receiptID).Scan(&status); err != nil || status != "failed" {
				t.Errorf("accepted task skipped persisted receipt failure: status=%s err=%v", status, err)
			}
			if running, err := db.LiveCapacity(ctx, time.Now()); err != nil || running.Jobs != 0 || running.PayerJobs["platform"] != 0 {
				t.Errorf("accepted task retained durable one-slot capacity: %+v, %v", running, err)
			}
			// A separate process must be able to use the payer's slot immediately,
			// rather than depending on receipt recovery or a process restart.
			other := &usage.Gate{Repository: db}
			if _, finish, err := other.BeginJob(usage.WithScope(ctx, station.ID, "next", kind)); err != nil {
				t.Error("next receipt was blocked by the failed task's capacity", err)
			} else {
				finish()
			}
		})
	}
}
