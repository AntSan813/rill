package store_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"

	"github.com/AntSan813/rill/internal/usage"
)

func TestOperationSpendIncludesHistoricalStagesAndReservedRetries(t *testing.T) {
	db, path, _, _ := admissionFixture(t)
	ledger, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	stages := []struct {
		operation string
		stages    []string
	}{
		{"writer", []string{"writer", "dialogue"}},
		{"reviewer", []string{"reviewer", "editorial_review"}},
		{"grouping", []string{"grouping", "story_frame", "story_frame_review"}},
		{"segue", []string{"segue", "transition_dialogue"}},
		{"assistant", []string{"assistant", "station_setup"}},
		{"matcher", []string{"matcher", "story_matching"}},
		{"judge", []string{"judge", "story_judge"}},
		{"speech", []string{"speech", "story_audio", "show_audio", "transition_audio", "voice_audition", "sponsor_spot"}},
	}
	for _, item := range stages {
		for i, stage := range item.stages {
			charge := usage.MicroUSD(125)
			event := usage.Event{
				Operation: usage.Operation{Provider: "deepseek", Model: "fixture", Namespace: "different-endpoint", Stage: stage},
				At:        admissionAt, Attempt: i + 1,
				Admission: &usage.Admission{State: "reserved", PayerID: "platform", ChargedMicroUSD: &charge},
			}
			raw, err := json.Marshal(event)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := ledger.Exec("INSERT INTO usage_events(at,station_id,data,admitted,payer_id,charged_microusd) VALUES(?,?,?,?,?,?)", admissionAt.UTC().Format("2006-01-02T15:04:05.000000000Z07:00"), "", string(raw), true, "platform", charge); err != nil {
				t.Fatal(err)
			}
		}
	}
	spend, err := db.OperationSpend(context.Background())
	if err != nil || len(spend) != len(stages) {
		t.Fatal(spend, err)
	}
	for i, row := range spend {
		want := usage.MicroUSD(125 * len(stages[i].stages))
		if row.Operation != stages[i].operation || row.SpentMicroUSD != want || row.UnknownCostAttempts != 0 {
			t.Fatalf("%s retries/reservations repriced, lost or misattributed: got %+v, want %d", stages[i].operation, row, want)
		}
	}
}
