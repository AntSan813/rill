package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

func legacyNoteFixture(t *testing.T) (secureFixture, *http.Cookie, string) {
	t.Helper()
	f := invitedFixture(t)
	admin := reportsAdmin(t, f)
	station := originalStation(t, f, "community")
	p := creatorPublishRequest(t, f, station, creatorDraftRequest(t, f, station, originalScript("Legacy note")), "legacy-note-pub", "style", "community")
	w := secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/channels/"+station.ID+"/feedback", domain.FeedbackInput{RequestID: "old", SegmentID: p.Segment.ID, Category: "audio", Text: "Old report"}, 200, nil)
	var receipt domain.FeedbackReceipt
	if err := json.Unmarshal(w.Body.Bytes(), &receipt); err != nil {
		t.Fatal(err)
	}
	return f, admin, receipt.ID
}

// Regression for Astra's legacy note-only probe: triaged maps to the existing
// open status, but a successful annotation must still be durable and versioned.
func TestLegacyNoteOnlyTriagePersistsAuditAndConflicts(t *testing.T) {
	f, admin, id := legacyNoteFixture(t)
	path := "/v1/admin/reports/" + id
	note := "Reproduced on two devices"
	w := secureRequest(t, f.handler, admin, "PATCH", path, map[string]any{"revision": 1, "status": "triaged", "note": note}, 200, nil)
	var updated domain.ListenerReport
	if err := json.Unmarshal(w.Body.Bytes(), &updated); err != nil || updated.Revision != 2 || updated.Status != "new" || !updated.Legacy {
		t.Fatalf("annotation did not advance its concurrency token: %s (%v)", w.Body.String(), err)
	}
	legacy, err := f.server.Store.FeedbackReport(context.Background(), id)
	if err != nil || legacy.Revision != 2 || legacy.Status != "open" {
		t.Fatal("legacy readers lost the shared revision", legacy, err)
	}
	secureRequest(t, f.handler, admin, "PATCH", path, map[string]any{"revision": 1, "status": "triaged", "note": "Stale note"}, 409, nil)
	secureRequest(t, f.handler, admin, "PATCH", path, map[string]any{"revision": 2, "status": "planned", "note": "  Scheduled investigation  "}, 200, nil)
	w = secureRequest(t, f.handler, admin, "PATCH", path, map[string]any{"revision": 3, "status": "new", "note": "  "}, 200, nil)
	if err := json.Unmarshal(w.Body.Bytes(), &updated); err != nil || updated.Revision != 3 {
		t.Fatal("empty annotation must remain a no-op", w.Body.String(), err)
	}
	w = secureRequest(t, f.handler, admin, "GET", path, nil, 200, nil)
	var detail struct {
		Report    domain.ListenerReport `json:"report"`
		Revisions []struct {
			domain.ListenerReportRevision
			Legacy bool `json:"legacy"`
		} `json:"revisions"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil || detail.Report.Revision != 3 || len(detail.Revisions) != 2 {
		t.Fatal("admin detail lost versioned notes", w.Body.String(), err)
	}
	for i, want := range []string{note, "Scheduled investigation"} {
		revision := detail.Revisions[i]
		if revision.ReportID != id || revision.Revision != i+2 || revision.Note != want || revision.Status != "new" || revision.ActorID == "" || revision.At.IsZero() || !revision.Legacy {
			t.Fatalf("legacy audit entry missing its annotation or identity: %+v", revision)
		}
	}
	secureRequest(t, f.handler, f.bobCookie, "GET", path, nil, 403, nil)
}

func TestLegacyNotesPreserveOldEndpointRevisionContract(t *testing.T) {
	f, admin, id := legacyNoteFixture(t)
	path, oldPath := "/v1/admin/reports/"+id, "/v1/admin/feedback/"+id
	secureRequest(t, f.handler, admin, "PATCH", path, map[string]any{"revision": 1, "status": "triaged", "note": "Investigating"}, 200, nil)
	secureRequest(t, f.handler, admin, "PATCH", oldPath, map[string]any{"revision": 1, "status": "resolved"}, 409, nil)
	secureRequest(t, f.handler, admin, "PATCH", oldPath, map[string]any{"revision": 2, "status": "resolved"}, 200, nil)
	// Old callers keep their existing unchanged-status no-op behavior.
	secureRequest(t, f.handler, admin, "PATCH", oldPath, map[string]any{"revision": 3, "status": "resolved"}, 200, nil)
	f.server.Now = func() time.Time { return now.Add(time.Minute) }
	secureRequest(t, f.handler, admin, "PATCH", path, map[string]any{"revision": 3, "status": "fixed", "note": "Confirmed resolution"}, 200, nil)
	legacy, err := f.server.Store.FeedbackReport(context.Background(), id)
	if err != nil || legacy.Revision != 4 || legacy.Status != "resolved" || !legacy.ResolvedAt.Equal(now) {
		t.Fatal("resolved annotation changed the original resolution clock", legacy, err)
	}
	w := secureRequest(t, f.handler, admin, "PATCH", path, map[string]any{"revision": 4, "status": "planned", "note": "Reopened after follow-up"}, 200, nil)
	var updated domain.ListenerReport
	if err := json.Unmarshal(w.Body.Bytes(), &updated); err != nil || updated.Revision != 5 || updated.Status != "new" {
		t.Fatal("old and new writers diverged", w.Body.String(), err)
	}
	revisions, err := f.server.Store.ListenerReportRevisions(context.Background(), id)
	if err != nil || len(revisions) != 3 || revisions[0].Revision != 2 || revisions[0].Note != "Investigating" || revisions[1].Revision != 4 || revisions[1].Note != "Confirmed resolution" || revisions[2].Revision != 5 || revisions[2].Note != "Reopened after follow-up" {
		t.Fatal("mixed writers lost notes or reconstructed old audit", revisions, err)
	}
}
