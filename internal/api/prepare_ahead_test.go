package api_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
)

func TestPreparationDepthAndBoundaryDisagreement(t *testing.T) {
	s, h := setup(t, &stationSpeech{})
	writer := &countingWriter{}
	s.Producer.Text = writer
	articles := []domain.Article{}
	for _, title := range []string{"Atlas releases model weights", "Robot navigation research", "Chip manufacturing expansion", "Compiler energy measurements"} {
		articles = append(articles, domain.Article{URL: "https://example.com/" + domain.Hash(title), Title: title, Publisher: "Example", Labels: []string{"AI"}, PublishedAt: now})
	}
	request(t, h, "POST", "/v1/sources/import", map[string]any{"articles": articles}, 200)
	path := "/v1/listeners/alice/stations/ai-tech/"
	initial := readSelection(t, request(t, h, "GET", path+"selection", nil, 200).Body.Bytes())
	var active editorial.ListeningPrepared
	if err := json.Unmarshal(request(t, h, "POST", path+"prepare", map[string]any{"expected_coverage_id": initial.Selected.CoverageID}, 200).Body.Bytes(), &active); err != nil {
		t.Fatal(err)
	}
	complete := true
	options := editorial.ListeningOptions{ActivePublicationID: active.Candidate.PublicationID, KnownCoverageIDs: initial.KnownCoverage, BaselineComplete: &complete}
	ahead := readSelection(t, request(t, h, "POST", path+"selection", options, 200).Body.Bytes())
	if ahead.PreparationDepth != 2 || len(ahead.Upcoming) != 2 {
		t.Fatal("incorrect preparation depth", ahead)
	}
	// Reject missing work outside the current window before successful
	// preparation changes readiness and exposes another production target.
	request(t, h, "POST", path+"prepare", map[string]any{"expected_coverage_id": ahead.Upcoming[1].CoverageID, "selection": options, "ahead": true}, 409)
	for _, candidate := range []editorial.ListeningCandidate{*ahead.Selected, ahead.Upcoming[0]} {
		request(t, h, "POST", path+"prepare", map[string]any{"expected_coverage_id": candidate.CoverageID, "selection": options, "ahead": true}, 200)
		options.PreparedCoverageIDs = append(options.PreparedCoverageIDs, candidate.CoverageID)
	}
	if writer.calls.Load() != 3 {
		t.Fatal("preparation exceeded current plus two", writer.calls.Load())
	}
	// A pending arrival keeps its scored production position and incoming count
	// while both existing recordings stay playable in their retained order.
	arrival := domain.Article{URL: "https://example.com/new-arrival", Title: "A new quantum research result", Publisher: "Example", Labels: []string{"AI"}, PublishedAt: now}
	request(t, h, "POST", "/v1/sources/import", map[string]any{"articles": []domain.Article{arrival}}, 200)
	pending := readSelection(t, request(t, h, "POST", path+"selection", options, 200).Body.Bytes())
	if pending.Selected.CoverageID != options.PreparedCoverageIDs[0] || len(pending.ProductionTargets) == 0 || pending.ProductionTargets[0].Title != arrival.Title || pending.IncomingCount == nil || *pending.IncomingCount != 1 {
		t.Fatal("pending arrival hid ready playback or lost production/count priority", pending)
	}
	request(t, h, "POST", path+"prepare", map[string]any{"expected_coverage_id": pending.ProductionTargets[0].CoverageID, "selection": options}, 409)
	request(t, h, "POST", path+"prepare", map[string]any{"expected_coverage_id": pending.Selected.CoverageID, "selection": options}, 200)
	if writer.calls.Load() != 3 {
		t.Fatal("cached fallback repurchased dialogue")
	}
	request(t, h, "POST", path+"prepare", map[string]any{"expected_coverage_id": pending.ProductionTargets[0].CoverageID, "selection": options, "ahead": true}, 200)
	injected := readSelection(t, request(t, h, "POST", path+"selection", options, 200).Body.Bytes())
	// Removing the arrival tier means becoming ready cannot interrupt prepared
	// pins. Only fresh breaking can do that; this ordinary arrival follows both.
	if injected.Selected.CoverageID != options.PreparedCoverageIDs[0] || injected.Upcoming[0].CoverageID != options.PreparedCoverageIDs[1] || injected.Upcoming[1].Title != arrival.Title || !injected.Selected.AudioReady || !injected.Upcoming[0].AudioReady || !injected.Upcoming[1].AudioReady {
		t.Fatal("boundary lost exact prepared work", injected)
	}
	// Exact boundary preparation rejects the ready arrival until the retained
	// pins have completed; incoming telemetry grants no boundary precedence.
	arrivalID := injected.Upcoming[1].CoverageID
	request(t, h, "POST", path+"prepare", map[string]any{"expected_coverage_id": arrivalID, "selection": options}, 409)
	request(t, h, "POST", path+"prepare", map[string]any{"expected_coverage_id": injected.Selected.CoverageID, "selection": options}, 200)
	options.CompletedCoverageIDs = []string{injected.Selected.CoverageID}
	request(t, h, "POST", path+"prepare", map[string]any{"expected_coverage_id": options.PreparedCoverageIDs[1], "selection": options}, 200)
	options.CompletedCoverageIDs = append(options.CompletedCoverageIDs, options.PreparedCoverageIDs[1])
	afterPins := readSelection(t, request(t, h, "POST", path+"selection", options, 200).Body.Bytes())
	if afterPins.Selected == nil || afterPins.Selected.CoverageID != arrivalID || afterPins.IncomingCount == nil || *afterPins.IncomingCount != 1 || !afterPins.Selected.AudioReady {
		t.Fatal("retained pins lost the ready arrival or acknowledged its count", afterPins)
	}
	request(t, h, "POST", path+"prepare", map[string]any{"expected_coverage_id": arrivalID, "selection": options}, 200)
	if writer.calls.Load() != 4 {
		t.Fatal("injection rewrote prepared stories", writer.calls.Load())
	}
	for _, coverage := range options.PreparedCoverageIDs {
		pool, err := s.Producer.ListeningPool(context.Background(), "alice", false, now)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, candidate := range pool {
			if candidate.CoverageID == coverage {
				found = candidate.ScriptReady
			}
		}
		if !found {
			t.Fatal("prepared script discarded", coverage)
		}
	}
}
