package api_test

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
)

type readingWriter struct{ calls atomic.Int32 }

func (w *readingWriter) Info() providers.Info { return (providers.Preview{}).Info() }
func (w *readingWriter) GenerateJSON(ctx context.Context, request providers.JSONRequest) (json.RawMessage, error) {
	w.calls.Add(1)
	return (providers.Preview{}).GenerateJSON(ctx, request)
}

type generatedListeningWriter struct{ readingWriter }

func (*generatedListeningWriter) Info() providers.Info {
	return providers.Info{Name: "generated-fixture", Mode: "generated"}
}

type blockedListeningWriter struct {
	started chan struct{}
	finish  chan struct{}
	once    sync.Once
}

func (w *blockedListeningWriter) Info() providers.Info { return (providers.Preview{}).Info() }
func (w *blockedListeningWriter) GenerateJSON(ctx context.Context, request providers.JSONRequest) (json.RawMessage, error) {
	w.once.Do(func() { close(w.started) })
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-w.finish:
	}
	return (providers.Preview{}).GenerateJSON(ctx, request)
}

func readSelection(t *testing.T, data []byte) editorial.ListeningSelection {
	t.Helper()
	var result editorial.ListeningSelection
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestFiniteSelectionReadsPrepareOnlyExactSelectedAndPreserveSharedQueue(t *testing.T) {
	speech := &segueSpeech{}
	s, handler := setup(t, speech)
	shared := importedShow(t, s, handler)
	writer := &readingWriter{}
	s.Producer.Text = writer
	ctx := context.Background()
	before, err := s.Store.PipelineCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	path := "/v1/listeners/alice/stations/ai-tech"
	var first editorial.ListeningSelection
	for i := 0; i < 3; i++ {
		w := request(t, handler, "POST", path+"/selection", map[string]any{}, 200)
		first = readSelection(t, w.Body.Bytes())
		if first.Selected == nil || !first.Selected.ScriptReady || first.Selected.AudioReady || first.Selected.PublicationID == "" || first.IncomingCount == nil || *first.IncomingCount != 0 {
			t.Fatalf("read selection lost exact cached script: %+v", first)
		}
		if w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatal("personalized selection was cacheable")
		}
	}
	after, _ := s.Store.PipelineCounts(ctx)
	if !reflect.DeepEqual(before, after) || writer.calls.Load() != 0 || speech.calls.Load() != 0 {
		t.Fatal("read-only selection produced dialogue, speech or persisted a manifest")
	}
	request(t, handler, "POST", path+"/prepare", map[string]any{"expected_coverage_id": domain.Hash("stale-expected")}, 409)
	if writer.calls.Load() != 0 || speech.calls.Load() != 0 {
		t.Fatal("already-stale selection spent a provider attempt")
	}
	w := request(t, handler, "POST", path+"/prepare", map[string]any{"expected_coverage_id": first.Selected.CoverageID}, 200)
	var prepared struct {
		editorial.ListeningPrepared
		Audio *struct {
			Key string `json:"key"`
		} `json:"audio"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &prepared); err != nil {
		t.Fatal(err)
	}
	if prepared.Audio == nil || !prepared.Candidate.AudioReady || prepared.Candidate.PublicationID != first.Selected.PublicationID || prepared.Segment.ID != shared.Items[0].SegmentID {
		t.Fatalf("preparation lost exact immutable candidate: %s", w.Body.String())
	}
	current, _ := s.Store.LatestShow(ctx, "ai-tech")
	if current.ID != shared.ID || writer.calls.Load() != 0 || speech.calls.Load() == 0 {
		t.Fatal("cached script preparation regenerated dialogue or replaced shared playout")
	}
	calls := speech.calls.Load()
	request(t, handler, "POST", "/v1/listeners/bob/stations/ai-tech/prepare", map[string]any{"expected_coverage_id": first.Selected.CoverageID}, 200)
	if speech.calls.Load() != calls {
		t.Fatal("second listener prepared the same recording again")
	}
	completion := map[string]any{"completion_id": "exact-occurrence", "station_id": "ai-tech", "publication_id": prepared.Candidate.PublicationID, "segment_id": prepared.Segment.ID, "coverage": prepared.Candidate.Coverage}
	request(t, handler, "POST", "/v1/listeners/alice/completed", completion, 200)
	finished := readSelection(t, request(t, handler, "GET", path+"/selection", nil, 200).Body.Bytes())
	if finished.Selected != nil || finished.State == "preparing" || finished.State == "ready" {
		t.Fatalf("durable completion replayed coverage: %+v", finished)
	}
	if finished.State != "reporting_unavailable" {
		t.Fatalf("unchecked source reporting appeared caught up: %+v", finished)
	}
	other := readSelection(t, request(t, handler, "GET", "/v1/listeners/bob/stations/ai-tech/selection", nil, 200).Body.Bytes())
	if other.Selected == nil || !other.Selected.AudioReady {
		t.Fatal("one listener's completion suppressed another listener or lost cache")
	}
}

func TestInvitedFiniteSelectionAndExactCompletionsRejectForgedIdentity(t *testing.T) {
	f := invitedFixture(t)
	ctx := context.Background()
	writer := &readingWriter{}
	f.server.Producer.Text = writer
	path := "/v1/listeners/" + f.alice.ListenerID + "/stations/" + f.station.ID
	spoof := map[string]string{"X-FinalFM-Listener": f.alice.ListenerID, "X-FinalFM-Admin": "true"}
	secureRequest(t, f.handler, nil, "POST", path+"/selection", map[string]any{}, 401, spoof)
	secureRequest(t, f.handler, f.bobCookie, "POST", path+"/selection", map[string]any{}, 403, spoof)
	bobPath := "/v1/listeners/" + f.bob.ListenerID + "/stations/" + f.station.ID
	secureRequest(t, f.handler, f.bobCookie, "POST", bobPath+"/selection", map[string]any{}, 404, spoof)
	secureRequest(t, f.handler, f.aliceCookie, "POST", path+"/selection", map[string]any{}, 403, map[string]string{"Origin": "https://untrusted.example"})
	selection := secureRequest(t, f.handler, f.aliceCookie, "POST", path+"/selection", map[string]any{}, 200, nil)
	if strings.Contains(selection.Body.String(), "UNPUBLISHED-GLOBAL-BODY") || writer.calls.Load() != 0 {
		t.Fatal("selection exposed mutable source body or wrote dialogue")
	}
	mapped, err := f.server.Store.StationCoverage(ctx, f.station.ID, f.segment.ID)
	if err != nil {
		t.Fatal(err)
	}
	body := map[string]any{"completion_id": "reliable-occurrence", "station_id": mapped.StationID, "publication_id": mapped.PublicationID, "segment_id": mapped.SegmentID, "coverage": mapped.Coverage}
	secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/listeners/"+f.bob.ListenerID+"/completed", body, 404, spoof)
	secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/listeners/"+f.alice.ListenerID+"/completed", body, 403, map[string]string{"Origin": "https://untrusted.example"})
	before, _ := f.server.Store.CompletionFacts(ctx, f.alice.ListenerID)
	if len(before) != 0 {
		t.Fatal("forged completion persisted an occurrence")
	}
	first := secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/listeners/"+f.alice.ListenerID+"/completed", body, 200, nil)
	f.server.Now = func() time.Time { return now.Add(time.Hour) }
	second := secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/listeners/"+f.alice.ListenerID+"/completed", body, 200, spoof)
	if first.Body.String() != second.Body.String() {
		t.Fatal("retry repriced/retimed or changed exact completion receipt")
	}
	wrong := mapped.Coverage
	wrong.Development++
	body["coverage"] = wrong
	secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/listeners/"+f.alice.ListenerID+"/completed", body, 409, nil)
	secureRequest(t, f.handler, f.bobCookie, "GET", "/v1/listeners/"+f.alice.ListenerID+"/completions", nil, 403, spoof)
	history := secureRequest(t, f.handler, f.aliceCookie, "GET", "/v1/listeners/"+f.alice.ListenerID+"/completions", nil, 200, nil)
	if !strings.Contains(history.Body.String(), mapped.CoverageID) || strings.Contains(history.Body.String(), f.alice.AccountID) {
		t.Fatal("exact history lost canonical coverage or exposed account provenance")
	}
	if err := f.server.Store.RevokeAccount(ctx, f.alice.AccountID, now); err != nil {
		t.Fatal(err)
	}
	secureRequest(t, f.handler, f.aliceCookie, "GET", path+"/selection", nil, 401, spoof)
}

func TestFiniteCreatorStyleActivePinAndCompletionDoNotReopenCoverage(t *testing.T) {
	f := invitedFixture(t)
	station := originalStation(t, f, "community")
	draft := creatorDraftRequest(t, f, station, originalScript("An exact creator coverage"))
	first := creatorPublishRequest(t, f, station, draft, "first", "style", "community")
	content := draft.Content
	content.Turns = append([]domain.Turn(nil), content.Turns...)
	content.Turns[0].Text = "Another wording of this same explanation."
	w := secureRequest(t, f.handler, f.aliceCookie, "PATCH", "/v1/channels/"+station.ID+"/drafts/"+draft.ID, map[string]any{"revision": draft.Revision, "content": content}, 200, nil)
	if err := json.Unmarshal(w.Body.Bytes(), &draft); err != nil {
		t.Fatal(err)
	}
	second := creatorPublishRequest(t, f, station, draft, "style", "style", "community")
	path := "/v1/listeners/" + f.bob.ListenerID + "/stations/" + station.ID + "/selection"
	active := secureRequest(t, f.handler, f.bobCookie, "POST", path, map[string]any{"active_publication_id": first.Publication.ID}, 200, nil)
	projection := readSelection(t, active.Body.Bytes())
	if projection.Selected != nil || projection.State != "caught_up" {
		t.Fatalf("superseded active publication requeued its style replacement: %s", active.Body.String())
	}
	secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/listeners/"+f.bob.ListenerID+"/completed", map[string]any{"completion_id": "old-pinned-occurrence", "station_id": station.ID, "publication_id": first.Publication.ID, "segment_id": first.Segment.ID, "coverage": first.Publication.Coverage()}, 200, nil)
	completed := readSelection(t, secureRequest(t, f.handler, f.bobCookie, "GET", path, nil, 200, nil).Body.Bytes())
	if completed.Selected != nil || second.Publication.Coverage() != first.Publication.Coverage() || completed.State != "caught_up" {
		t.Fatalf("completed style rewrite reopened station coverage: %+v", completed)
	}
}

func TestFiniteSourceDeselectionRewritesUnheardCoverageWithoutReopeningHeard(t *testing.T) {
	s, h := setup(t, &stationSpeech{})
	sources, topics := stationCatalog(t, s)
	selected, removed := sources[0], sources[1]
	title := "Aurora AI research benchmark released"
	report := domain.Article{URL: "https://example.com/finite-selected", Publisher: selected.Name, Title: title, Excerpt: "The Aurora paper reports results on a documented evaluation dataset.", PublishedAt: now.Add(-time.Hour)}
	corroboration := report
	corroboration.URL, corroboration.Publisher = "https://example.com/finite-removed", removed.Name
	importStationReports(t, s, selected, []domain.Article{report})
	importStationReports(t, s, removed, []domain.Article{corroboration})
	writer := &countingWriter{}
	s.Producer.Text = writer
	station := newStation(t, h, "alice", "community", "Both source snapshots", []string{selected.ID, removed.ID}, []string{topics["Research"].ID})
	path := "/v1/channels/" + station.ID
	var shared domain.Show
	if err := json.Unmarshal(preparedActorRequest(t, s, h, "alice", "POST", path+"/produce", map[string]int{"count": 1}, 200).Body.Bytes(), &shared); err != nil {
		t.Fatal(err)
	}
	original, err := s.Store.Segment(context.Background(), shared.Items[0].SegmentID)
	if err != nil || len(original.Sources) != 2 {
		t.Fatalf("fixture did not publish both exact source snapshots: %+v %v", original, err)
	}
	mapping, err := s.Store.StationCoverage(context.Background(), station.ID, original.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Retain the old finite manifest and WAV so deselection must reject a
	// complete cached recording containing evidence the station now excludes.
	actorRequest(t, h, "bob", "POST", "/v1/listeners/bob/stations/"+station.ID+"/prepare", map[string]any{"expected_coverage_id": mapping.CoverageID}, 200)
	actorRequest(t, h, "alice", "POST", "/v1/listeners/alice/completed", map[string]any{"completion_id": "already-heard", "station_id": station.ID, "publication_id": mapping.PublicationID, "segment_id": original.ID, "coverage": mapping.Coverage}, 200)
	station = decodeStation(t, actorRequest(t, h, "alice", "PATCH", path+"/curation", map[string]any{"settings_version": station.SettingsVersion, "source_ids": []string{selected.ID}, "topic_ids": station.TopicIDs, "curation": station.CurationSettings()}, 200))
	calls := writer.calls.Load()
	listenerPath := "/v1/listeners/bob/stations/" + station.ID
	pending := readSelection(t, actorRequest(t, h, "bob", "GET", listenerPath+"/selection", nil, 200).Body.Bytes())
	if pending.Selected == nil || pending.Selected.ScriptReady || pending.Selected.CoverageID != mapping.CoverageID || writer.calls.Load() != calls {
		t.Fatalf("deselection served old scoped script, wrote on read, or advanced coverage: %+v", pending)
	}
	heard := readSelection(t, actorRequest(t, h, "alice", "GET", "/v1/listeners/alice/stations/"+station.ID+"/selection", nil, 200).Body.Bytes())
	if heard.Selected != nil || writer.calls.Load() != calls {
		t.Fatal("completed coverage prepared a source/settings rewrite")
	}
	preparedResponse := actorRequest(t, h, "bob", "POST", listenerPath+"/prepare", map[string]any{"expected_coverage_id": mapping.CoverageID}, 200)
	var prepared editorial.ListeningPrepared
	if err := json.Unmarshal(preparedResponse.Body.Bytes(), &prepared); err != nil {
		t.Fatal(err)
	}
	if prepared.Segment.ID == original.ID || len(prepared.Segment.Sources) != 1 || prepared.Segment.Sources[0].Publisher != selected.Name || prepared.Candidate.CoverageID != mapping.CoverageID || !prepared.Candidate.FirstEligibleAt.Equal(mapping.FirstEligibleAt) {
		t.Fatalf("scope rewrite changed heard/age or retained removed evidence: %+v", prepared)
	}
	if current, _ := s.Store.LatestShow(context.Background(), station.ID); current.ID != shared.ID {
		t.Fatal("scope rewrite personalized shared automatic playout")
	}
	actorRequest(t, h, "bob", "GET", "/v1/segments/"+original.ID, nil, 200)
	// An unrelated global development followed by a cast rewrite must not
	// borrow that global revision as another station-heard development.
	corroboration.Excerpt = "Correction: an unselected contract was canceled after a separate investigation."
	importStationReports(t, s, removed, []domain.Article{corroboration})
	oldGlobal := prepared.Segment.Development()
	station.Hosts[0].Personality += " Use concise contextual questions."
	station = decodeStation(t, actorRequest(t, h, "alice", "PATCH", path+"/hosts", map[string]any{"settings_version": station.SettingsVersion, "hosts": station.Hosts}, 200))
	var rewritten domain.Show
	if err := json.Unmarshal(preparedActorRequest(t, s, h, "bob", "POST", path+"/produce", map[string]int{"count": 1}, 200).Body.Bytes(), &rewritten); err != nil {
		t.Fatal(err)
	}
	castSegment, _ := s.Store.Segment(context.Background(), rewritten.Items[0].SegmentID)
	castCoverage, _ := s.Store.StationCoverage(context.Background(), station.ID, castSegment.ID)
	if castSegment.Development() != oldGlobal || rewritten.Items[0].Mode != "recap" || castCoverage.CoverageID != mapping.CoverageID || !castCoverage.FirstEligibleAt.Equal(mapping.FirstEligibleAt) {
		t.Fatalf("cast rewrite after deselected development reopened heard coverage: segment=%+v coverage=%+v", castSegment, castCoverage)
	}
	heard = readSelection(t, actorRequest(t, h, "alice", "GET", "/v1/listeners/alice/stations/"+station.ID+"/selection", nil, 200).Body.Bytes())
	if heard.Selected != nil {
		t.Fatal("style/global revision reopened durable station heard key")
	}
}

func TestFinitePreparationPinsAdmittedCoverageWhenAnotherArrivalRanksAhead(t *testing.T) {
	s, h := setup(t, &segueSpeech{})
	writer := &blockedListeningWriter{started: make(chan struct{}), finish: make(chan struct{})}
	s.Producer.Text = writer
	var finish sync.Once
	release := func() { finish.Do(func() { close(writer.finish) }) }
	t.Cleanup(release)
	firstReport := domain.Article{URL: "https://example.com/preparing-c", Publisher: "Example", Title: "A robotics experiment measures navigation", Excerpt: "This fictional result is pinned before another arrival.", PublishedAt: now.Add(-time.Hour)}
	request(t, h, "POST", "/v1/sources/import", map[string]any{"articles": []domain.Article{firstReport}}, 200)
	path := "/v1/listeners/alice/stations/ai-tech"
	first := readSelection(t, request(t, h, "GET", path+"/selection", nil, 200).Body.Bytes())
	if first.Selected == nil || first.Selected.ScriptReady {
		t.Fatal("fixture needs an unscripted selected coverage")
	}
	done := make(chan []byte, 1)
	go func() {
		w := request(t, h, "POST", path+"/prepare", map[string]any{"expected_coverage_id": first.Selected.CoverageID}, 200)
		done <- w.Body.Bytes()
	}()
	select {
	case <-writer.started:
	case <-time.After(5 * time.Second):
		t.Fatal("explicit preparation never reached the fixture writer")
	}
	secondReport := domain.Article{URL: "https://example.com/arriving-d", Publisher: "Example", Title: "An independent compiler energy study publishes results", Excerpt: "Another eligible fictional coverage arrives while the first writes.", PublishedAt: now.Add(-time.Minute)}
	request(t, h, "POST", "/v1/sources/import", map[string]any{"articles": []domain.Article{secondReport}}, 200)
	next := readSelection(t, request(t, h, "POST", path+"/selection", map[string]any{"known_coverage_ids": first.KnownCoverage, "baseline_complete": true}, 200).Body.Bytes())
	if next.Selected == nil || next.Selected.CoverageID == first.Selected.CoverageID || next.IncomingCount == nil || *next.IncomingCount != 1 {
		t.Fatalf("arrival failed to enter pure selection while preparation waited: %+v", next)
	}
	release()
	select {
	case data := <-done:
		var prepared editorial.ListeningPrepared
		if err := json.Unmarshal(data, &prepared); err != nil {
			t.Fatal(err)
		}
		if prepared.Candidate.CoverageID != first.Selected.CoverageID || prepared.Segment.StoryID != first.Selected.StoryID || len(prepared.Segment.Sources) != 1 || prepared.Segment.Sources[0].URL != firstReport.URL {
			t.Fatalf("later arrival churned/repinned already admitted work: %s", data)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("pinned preparation did not finish")
	}
	if _, err := s.Store.LatestShow(context.Background(), "ai-tech"); err == nil {
		t.Fatal("a single listener preparation activated a shared queue")
	}
}

func TestFiniteCachedPreparationSurvivesStopWithoutNewAttemptAndStatusIsHonest(t *testing.T) {
	f := invitedFixture(t)
	var calls atomic.Int32
	policy, _ := controlledFixture(t, f, &calls, false)
	station := originalStation(t, f, "community")
	draft := creatorDraftRequest(t, f, station, originalScript("A cached exact creator conversation"))
	pub := creatorPublishRequest(t, f, station, draft, "publish", "style", "community")
	path := "/v1/listeners/" + f.bob.ListenerID + "/stations/" + station.ID
	selected := readSelection(t, secureRequest(t, f.handler, f.bobCookie, "GET", path+"/selection", nil, 200, nil).Body.Bytes())
	if selected.Selected == nil || selected.Selected.Coverage != pub.Publication.Coverage() {
		t.Fatal("fixture lost exact manual publication selection")
	}
	secureRequest(t, f.handler, f.bobCookie, "POST", path+"/prepare", map[string]any{"expected_coverage_id": selected.Selected.CoverageID}, 200, nil)
	firstCalls := calls.Load()
	if firstCalls == 0 {
		t.Fatal("fake transport was never admitted for recording")
	}
	policy.Stopped = true
	if _, err := f.server.Store.SaveProductionPolicy(context.Background(), policy, policy.Version); err != nil {
		t.Fatal(err)
	}
	w := secureRequest(t, f.handler, f.bobCookie, "GET", path+"/selection", nil, 200, nil)
	ready := readSelection(t, w.Body.Bytes())
	if ready.State != "ready" || ready.Selected == nil || !ready.Selected.AudioReady || !strings.Contains(w.Body.String(), "production_stopped") {
		t.Fatalf("Stop hid playable cache or its production status: %s", w.Body.String())
	}
	secureRequest(t, f.handler, f.bobCookie, "POST", path+"/prepare", map[string]any{"expected_coverage_id": selected.Selected.CoverageID}, 200, nil)
	if calls.Load() != firstCalls {
		t.Fatal("cached prepare after Stop spent another attempt")
	}
	secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/listeners/"+f.bob.ListenerID+"/completed", map[string]any{"completion_id": "cached-completed", "station_id": station.ID, "publication_id": pub.Publication.ID, "segment_id": pub.Segment.ID, "coverage": pub.Publication.Coverage()}, 200, nil)
	done := readSelection(t, secureRequest(t, f.handler, f.bobCookie, "GET", path+"/selection", nil, 200, nil).Body.Bytes())
	if done.Selected != nil || done.State != "production_blocked" {
		t.Fatalf("Stop appeared as a healthy exhausted station: %+v", done)
	}
	report, err := f.server.Store.ProductionReport(context.Background())
	if err != nil || report.Totals.Charged != int64(firstCalls) {
		t.Fatalf("cache or completion changed durable attempt charges: %+v %v", report, err)
	}
}

func TestExactStationCoverageReadIsReadOnlyAndRequiresAuthorizedMembership(t *testing.T) {
	f := invitedFixture(t)
	ctx := context.Background()
	path := "/v1/listeners/" + f.alice.ListenerID + "/stations/" + f.station.ID + "/segments/" + f.segment.ID + "/coverage"
	before, err := f.server.Store.PipelineCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		w := secureRequest(t, f.handler, f.aliceCookie, "GET", path, nil, 200, nil)
		var value domain.StationCoverage
		if err := json.Unmarshal(w.Body.Bytes(), &value); err != nil {
			t.Fatal(err)
		}
		if value.StationID != f.station.ID || value.SegmentID != f.segment.ID || value.PublicationID == "" || value.CoverageID != value.Coverage.ID() || value.GlobalDevelopment != f.segment.Development() || w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("read lost canonical immutable association: %+v", value)
		}
	}
	after, _ := f.server.Store.PipelineCounts(ctx)
	events, err := f.server.Store.UsageEvents(ctx, now.Add(-time.Hour), "")
	if err != nil || len(events) != 0 || !reflect.DeepEqual(before, after) {
		t.Fatal("coverage metadata read wrote/generates", err)
	}
	spoof := map[string]string{"X-FinalFM-Listener": f.alice.ListenerID, "X-FinalFM-Admin": "true"}
	secureRequest(t, f.handler, nil, "GET", path, nil, 401, spoof)
	secureRequest(t, f.handler, f.bobCookie, "GET", path, nil, 403, spoof)
	bobPath := "/v1/listeners/" + f.bob.ListenerID + "/stations/" + f.station.ID + "/segments/" + f.segment.ID + "/coverage"
	secureRequest(t, f.handler, f.bobCookie, "GET", bobPath, nil, 404, spoof)
	wrongStation := "/v1/listeners/" + f.alice.ListenerID + "/stations/ai-tech/segments/" + f.segment.ID + "/coverage"
	secureRequest(t, f.handler, f.aliceCookie, "GET", wrongStation, nil, 404, nil)
	station := originalStation(t, f, "community")
	draft := creatorDraftRequest(t, f, station, originalScript("An explicitly withdrawable creator publication"))
	pub := creatorPublishRequest(t, f, station, draft, "public-first", "style", "community")
	publicPath := "/v1/listeners/" + f.bob.ListenerID + "/stations/" + station.ID + "/segments/" + pub.Segment.ID + "/coverage"
	secureRequest(t, f.handler, f.bobCookie, "GET", publicPath, nil, 200, nil)
	secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/channels/"+station.ID+"/publications/"+pub.Publication.ID+"/withdraw", map[string]any{}, 200, nil)
	secureRequest(t, f.handler, f.bobCookie, "GET", publicPath, nil, 404, nil)
	// Real legacy membership with no reliable development stays unknown; the
	// handler must not fill a development from today's mutable Story.
	unknown := domain.Segment{ID: domain.Hash("unknown-legacy"), CacheKey: domain.Hash("unknown-cache"), StoryID: f.segment.StoryID, CreatedAt: now}
	legacy := domain.Show{ID: domain.Hash("unknown-show"), ChannelID: "ai-tech", CreatedAt: now, Items: []domain.ShowItem{{SegmentID: unknown.ID}}}
	if err := f.server.Store.Publish(ctx, legacy, []domain.Segment{unknown}); err != nil {
		t.Fatal(err)
	}
	unknownPath := "/v1/listeners/" + f.bob.ListenerID + "/stations/ai-tech/segments/" + unknown.ID + "/coverage"
	w := secureRequest(t, f.handler, f.bobCookie, "GET", unknownPath, nil, 404, nil)
	if !strings.Contains(w.Body.String(), "coverage_unknown") {
		t.Fatal("unreliable legacy mapping was presented as canonical coverage")
	}
}

func TestFiniteLocalPreviewCanPublishExactScriptForDeviceVoices(t *testing.T) {
	for _, mode := range []string{"disabled", "nil_audio", "nil_speech"} {
		t.Run(mode, func(t *testing.T) {
			s, h := setup(t, providers.DisabledSpeech{})
			writer := &readingWriter{}
			s.Producer.Text = writer
			if mode == "nil_audio" {
				s.Audio = nil
			} else if mode == "nil_speech" {
				s.Audio.Speech = nil
			}
			article := domain.Article{URL: "https://example.com/device-preview", Publisher: "Example", Title: "A fictional AI device preview", Excerpt: "An attributed fixture excerpt.", PublishedAt: now.Add(-time.Hour)}
			request(t, h, "POST", "/v1/sources/import", map[string]any{"articles": []domain.Article{article}}, 200)
			path := "/v1/listeners/alice/stations/ai-tech"
			selected := readSelection(t, request(t, h, "GET", path+"/selection", nil, 200).Body.Bytes())
			if selected.Selected == nil || selected.Selected.ScriptReady || writer.calls.Load() != 0 {
				t.Fatal("preview selection generated or omitted the unscripted candidate")
			}
			w := request(t, h, "POST", path+"/prepare", map[string]any{"expected_coverage_id": selected.Selected.CoverageID}, 200)
			var result struct {
				editorial.ListeningPrepared
				Audio            json.RawMessage `json:"audio"`
				PreparationError struct {
					Code string `json:"code"`
				} `json:"preparation_error"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if writer.calls.Load() != 1 || result.Segment.Review != "source-excerpt-preview" || result.Candidate.CoverageID != selected.Selected.CoverageID || !result.Candidate.ScriptReady || result.Candidate.AudioReady || len(result.Audio) != 0 || result.PreparationError.Code != "speech_unavailable" {
				t.Fatalf("preview was not an exact disclosed script without recorded audio: %s", w.Body.String())
			}
			association, err := s.Store.StationCoverage(context.Background(), "ai-tech", result.Segment.ID)
			if err != nil || association.PublicationID != result.Candidate.PublicationID || association.CoverageID != result.Candidate.CoverageID {
				t.Fatalf("device preview did not publish an exact immutable association: %+v %v", association, err)
			}
			events, err := s.Store.UsageEvents(context.Background(), now.Add(-time.Hour), "")
			if err != nil || len(events) != 0 {
				t.Fatalf("preview reserved a provider transport attempt: %+v %v", events, err)
			}
			if _, err := s.Store.LatestShow(context.Background(), "ai-tech"); err == nil {
				t.Fatal("device preview replaced shared playout")
			}
		})
	}
}

func TestFiniteGeneratedTextWithUnavailableSpeechDeniesBeforePreparation(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	writer := &generatedListeningWriter{}
	s.Producer.Text = writer
	article := domain.Article{URL: "https://example.com/generated-speech-missing", Publisher: "Example", Title: "A fictional AI generated-provider fixture", Excerpt: "An attributed fixture excerpt.", PublishedAt: now.Add(-time.Hour)}
	request(t, h, "POST", "/v1/sources/import", map[string]any{"articles": []domain.Article{article}}, 200)
	path := "/v1/listeners/alice/stations/ai-tech"
	selected := readSelection(t, request(t, h, "GET", path+"/selection", nil, 200).Body.Bytes())
	before, err := s.Store.PipelineCounts(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	w := request(t, h, "POST", path+"/prepare", map[string]any{"expected_coverage_id": selected.Selected.CoverageID}, 409)
	after, err := s.Store.PipelineCounts(context.Background())
	if err != nil || writer.calls.Load() != 0 || !reflect.DeepEqual(before, after) || !strings.Contains(w.Body.String(), "speech_unavailable") {
		t.Fatalf("missing speech allowed generated text preparation: %s %v", w.Body.String(), err)
	}
}
