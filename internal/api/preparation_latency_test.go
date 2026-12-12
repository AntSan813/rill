package api_test

import (
	"context"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
)

func TestPublishedRecordingPreparationDoesNotWaitForAnotherStoryWriter(t *testing.T) {
	s, h := setup(t, testSpeech{})
	f, _, _ := finitePreparationFixture(t, s, 10)
	f.finishReview()
	f.finishSpeech()
	importFinitePreparationReport(t, s)
	path := "/v1/listeners/alice/stations/ai-tech"
	selection := readSelection(t, request(t, h, "GET", path+"/selection", nil, 200).Body.Bytes())
	published, err := s.Producer.PrepareListening(context.Background(), selection.Selected.CoverageID, "alice", false)
	if err != nil {
		t.Fatal(err)
	}
	if published.Segment.Review != "model-reviewed" {
		t.Fatal("fixture did not freeze a reviewed conversation")
	}
	sources, _ := stationCatalog(t, s)
	importStationReports(t, s, sources[0], []domain.Article{{URL: "https://example.com/other-writing-fixture", Publisher: sources[0].Name, Title: "A fictional AI hardware facility opens", Excerpt: "A separate bounded source fixture for the pending writer.", PublishedAt: now}})
	pool, err := s.Producer.ListeningPool(context.Background(), "alice", false, now)
	if err != nil {
		t.Fatal(err)
	}
	var other editorial.ListeningCandidate
	for _, candidate := range pool {
		if candidate.CoverageID != published.Candidate.CoverageID {
			other = candidate
			break
		}
	}
	if other.CoverageID == "" || other.ScriptReady {
		t.Fatal("fixture needs an unrelated unwritten story")
	}
	writer := &blockedListeningWriter{started: make(chan struct{}), finish: make(chan struct{})}
	s.Producer.Text = writer
	done := make(chan error, 1)
	go func() {
		_, err := s.Producer.PrepareListening(context.Background(), other.CoverageID, "alice", false)
		done <- err
	}()
	defer func() { close(writer.finish); transitionAwait(t, done) }()
	transitionAwait(t, writer.started)
	result := asyncFinitePreparation(t, h, context.Background(), path, published.Candidate.CoverageID, nil, editorial.ListeningOptions{PassedCoverageIDs: []string{other.CoverageID}})
	ready := finitePreparedResult(t, transitionAwait(t, result))
	if ready.Audio == nil || !ready.Candidate.AudioReady || ready.Segment.ID != published.Segment.ID || ready.Show.ID != published.Show.ID || ready.Candidate.PublicationID != published.Candidate.PublicationID {
		t.Fatal("recording retry lost the exact reviewed publication")
	}
	report, err := s.Store.ProductionReport(context.Background())
	if err != nil || report.Totals.Charged != 3 || f.assessment.Load() != 0 || f.dialogue.Load() != 1 || f.review.Load() != 1 || f.speech.Load() != 1 {
		t.Fatal("published recording retry repeated editorial work or lost accounting", report, err)
	}
}
