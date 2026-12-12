package api_test

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

type continuationCoverage struct {
	domain.StationCoverage
	Eligible *bool `json:"continuation_eligible"`
}

func decodeContinuation(t *testing.T, data []byte) continuationCoverage {
	t.Helper()
	var value continuationCoverage
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func TestContinuationEligibilityIsReadOnlyAndIndependentOfRundownPriority(t *testing.T) {
	f := invitedFixture(t)
	station := originalStation(t, f, "community")
	first := creatorPublishRequest(t, f, station, creatorDraftRequest(t, f, station, originalScript("The original published conversation")), "continue-first", "style", "community")
	// An unrelated newer publication can lead a truncated rundown without
	// making this exact previously confirmed publication ineligible.
	creatorPublishRequest(t, f, station, creatorDraftRequest(t, f, station, originalScript("An unrelated newly published conversation")), "continue-newer", "style", "community")
	path := "/v1/listeners/" + f.bob.ListenerID + "/stations/" + station.ID + "/segments/" + first.Segment.ID + "/coverage"
	legacy := decodeContinuation(t, secureRequest(t, f.handler, f.bobCookie, "GET", path, nil, 200, nil).Body.Bytes())
	if legacy.Eligible != nil {
		t.Fatal("ordinary historical read acquired continuation semantics")
	}
	writer := &readingWriter{}
	f.server.Producer.Text = writer
	ctx := context.Background()
	before, err := f.server.Store.PipelineCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	usageBefore, err := f.server.Store.UsageEvents(ctx, now.Add(-time.Hour), "")
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		w := secureRequest(t, f.handler, f.bobCookie, "GET", path+"?continuation=1", nil, 200, nil)
		value := decodeContinuation(t, w.Body.Bytes())
		if value.Eligible == nil || !*value.Eligible || value.StationCoverage != legacy.StationCoverage {
			t.Fatalf("new priority lost exact eligible publication: %+v", value)
		}
		if w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatal("continuation access projection is cacheable")
		}
	}
	after, _ := f.server.Store.PipelineCounts(ctx)
	usageAfter, _ := f.server.Store.UsageEvents(ctx, now.Add(-time.Hour), "")
	if !reflect.DeepEqual(before, after) || !reflect.DeepEqual(usageBefore, usageAfter) || writer.calls.Load() != 0 {
		t.Fatal("continuation reads generated dialogue, charged providers or persisted state")
	}
	spoof := map[string]string{"X-FinalFM-Listener": f.bob.ListenerID, "X-FinalFM-Admin": "true"}
	secureRequest(t, f.handler, f.aliceCookie, "GET", path+"?continuation=1", nil, 403, spoof)
}

func TestContinuationEligibilityRejectsExcludedSourceButRetainsHistoricalRead(t *testing.T) {
	s, h := setup(t, &stationSpeech{})
	sources, topics := stationCatalog(t, s)
	selected, removed := sources[0], sources[1]
	report := domain.Article{URL: "https://example.com/continue-selected", Publisher: selected.Name, Title: "Aurora AI research benchmark released", Excerpt: "The Aurora paper reports results on a documented evaluation dataset.", PublishedAt: now.Add(-time.Hour)}
	corroboration := report
	corroboration.URL, corroboration.Publisher = "https://example.com/continue-removed", removed.Name
	importStationReports(t, s, selected, []domain.Article{report})
	importStationReports(t, s, removed, []domain.Article{corroboration})
	writer := &countingWriter{}
	s.Producer.Text = writer
	station := newStation(t, h, "alice", "community", "Continuation evidence scope", []string{selected.ID, removed.ID}, []string{topics["Research"].ID})
	var show domain.Show
	if err := json.Unmarshal(preparedActorRequest(t, s, h, "alice", "POST", "/v1/channels/"+station.ID+"/produce", map[string]int{"count": 1}, 200).Body.Bytes(), &show); err != nil {
		t.Fatal(err)
	}
	segmentID := show.Items[0].SegmentID
	path := "/v1/listeners/bob/stations/" + station.ID + "/segments/" + segmentID + "/coverage"
	before := decodeContinuation(t, actorRequest(t, h, "bob", "GET", path+"?continuation=1", nil, 200).Body.Bytes())
	if before.Eligible == nil || !*before.Eligible {
		t.Fatal("initial exact source scope was not eligible")
	}
	actorRequest(t, h, "alice", "PATCH", "/v1/channels/"+station.ID+"/curation", map[string]any{"settings_version": station.SettingsVersion, "source_ids": []string{selected.ID}, "topic_ids": station.TopicIDs, "curation": station.CurationSettings()}, 200)
	calls := writer.calls.Load()
	after := decodeContinuation(t, actorRequest(t, h, "bob", "GET", path+"?continuation=1", nil, 200).Body.Bytes())
	if after.Eligible == nil || *after.Eligible || after.StationCoverage != before.StationCoverage {
		t.Fatal("historically readable excluded-source snapshot remained eligible for continuation")
	}
	actorRequest(t, h, "bob", "GET", path, nil, 200)
	if writer.calls.Load() != calls {
		t.Fatal("eligibility/history reads regenerated a source-scope rewrite")
	}
}

func TestContinuationEligibilityPreservesWithdrawalAndCurrentAudienceChecks(t *testing.T) {
	f := invitedFixture(t)
	station := originalStation(t, f, "community")
	pub := creatorPublishRequest(t, f, station, creatorDraftRequest(t, f, station, originalScript("A withdrawable confirmed successor")), "continue-withdraw", "style", "community")
	path := "/v1/listeners/" + f.bob.ListenerID + "/stations/" + station.ID + "/segments/" + pub.Segment.ID + "/coverage?continuation=1"
	before := decodeContinuation(t, secureRequest(t, f.handler, f.bobCookie, "GET", path, nil, 200, nil).Body.Bytes())
	if before.Eligible == nil || !*before.Eligible {
		t.Fatal("live publication missing eligibility")
	}
	secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/channels/"+station.ID+"/publications/"+pub.Publication.ID+"/withdraw", map[string]any{}, 200, nil)
	secureRequest(t, f.handler, f.bobCookie, "GET", path, nil, 404, nil)
	private := originalStation(t, f, "private")
	privatePub := creatorPublishRequest(t, f, private, creatorDraftRequest(t, f, private, originalScript("Private owner conversation")), "continue-private", "style", "private")
	privatePath := "/v1/listeners/" + f.bob.ListenerID + "/stations/" + private.ID + "/segments/" + privatePub.Segment.ID + "/coverage?continuation=1"
	secureRequest(t, f.handler, f.bobCookie, "GET", privatePath, nil, 404, nil)
}

func TestContinuationEligibilityRetainsCachedPolicyFallback(t *testing.T) {
	ctx := context.Background()
	s, h := setup(t, testSpeech{})
	f, _, _ := finitePreparationFixture(t, s, 20)
	f.finishReview()
	f.finishSpeech()
	importFinitePreparationReport(t, s)
	s.Workflows = &fixtureWorkflows{connected: true}
	channel := s.Producer.SnapshotChannel()
	stories, err := s.Store.Stories(ctx)
	if err != nil || len(stories) != 1 {
		t.Fatal("missing retained-policy report", err)
	}
	story := stories[0]
	segment := domain.Segment{ID: "continue-retained-policy", CacheKey: "continue-retained-policy", ChannelID: channel.ID, StoryID: story.ID, StoryVersion: story.Version, DevelopmentVersion: story.Development(), Title: story.Title, Mode: "new", Format: domain.FormatDiscussion, Sources: story.Sources, Hosts: channel.Hosts, CreatedAt: now, Writer: "fixture", Review: "model-reviewed", WritingEvidenceVersion: "reporting-input-v1", Turns: []domain.Turn{
		{HostID: channel.Hosts[0].ID, Kind: "fact", Text: "The fictional report describes a research evaluation.", SourceIDs: []string{story.Sources[0].ID}},
		{HostID: channel.Hosts[1].ID, Kind: "commentary", Text: "The practical implications remain uncertain."},
	}}
	coverage := domain.AutomaticCoverage(channel.ID, story.ID, "new", nil, story.LatestPublishedAt)
	coverage.SegmentID, coverage.PublicationID, coverage.AssociatedAt = segment.ID, domain.AutomaticPublicationID(channel.ID, segment.ID), now
	show := domain.Show{ID: domain.Hash("continue-fallback-show"), ChannelID: channel.ID, Hosts: channel.Hosts, CreatedAt: now, Items: []domain.ShowItem{{SegmentID: segment.ID, StoryID: story.ID, Title: story.Title, Mode: "new", Coverage: &coverage}}}
	if err = s.Store.PublishPrepared(ctx, show, []domain.Segment{segment}, channel.SettingsVersion, "alice", false); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Audio.RenderSegment(usage.WithScope(ctx, channel.ID, story.ID, "story_audio"), segment, segment.Hosts); err != nil {
		t.Fatal(err)
	}
	value := decodeContinuation(t, request(t, h, "GET", "/v1/listeners/alice/stations/ai-tech/segments/"+segment.ID+"/coverage?continuation=1", nil, 200).Body.Bytes())
	if value.Eligible == nil || !*value.Eligible || f.dialogue.Load() != 0 || f.review.Load() != 0 {
		t.Fatal("retained cached fallback became unavailable or purchased replacement work")
	}
}

func TestContinuationEligibilityKeepsFullFrameAfterBaselineCompletion(t *testing.T) {
	ctx := context.Background()
	s, h := setup(t, testSpeech{})
	report := domain.Article{URL: "https://example.com/continue-frame", Publisher: "Fixture", Title: "Fictional AI control evaluation", Excerpt: "The original fictional evaluation result.", PublishedAt: now.Add(-time.Hour)}
	request(t, h, "POST", "/v1/sources/import", map[string]any{"articles": []domain.Article{report}}, 200)
	baseline := cachedFrameTarget(t, s, false)
	s.Producer.Text = &historyFrameWriter{citation: baseline.Story.Sources[0].ID}
	first, err := s.Producer.PrepareListening(ctx, baseline.Coverage.ID(), "alice", false)
	if err != nil {
		t.Fatal(err)
	}
	report.Excerpt, report.PublishedAt = "A new fictional evaluation establishes a different measured result.", now.Add(-time.Minute)
	request(t, h, "POST", "/v1/sources/import", map[string]any{"articles": []domain.Article{report}}, 200)
	target := cachedFrameTarget(t, s, true)
	if target.Sequence != 2 {
		t.Fatal("fixture requires the next approved development")
	}
	full, err := s.Producer.PrepareListening(ctx, target.Coverage.ID(), "alice", false)
	if err != nil || full.Candidate.ExplanationKind != domain.ExplanationFull {
		t.Fatal("lookahead must prepare the full explanation before baseline completion", err)
	}
	// Completing A during its boundary must not revoke full B already selected
	// during A, even though the listener can now prefer a follow-up variant.
	request(t, h, "POST", "/v1/listeners/alice/completed", map[string]any{"completion_id": "continuation-frame-baseline", "station_id": baseline.Frame.StationID, "publication_id": first.Candidate.PublicationID, "segment_id": first.Segment.ID, "coverage": baseline.Coverage}, 200)
	selection := readSelection(t, request(t, h, "GET", "/v1/listeners/alice/stations/ai-tech/selection", nil, 200).Body.Bytes())
	if selection.Selected == nil || selection.Selected.ExplanationKind != domain.ExplanationFollowUp {
		t.Fatal("accepted baseline did not change the preferred variant")
	}
	path := "/v1/listeners/alice/stations/ai-tech/segments/" + full.Segment.ID + "/coverage?continuation=1"
	value := decodeContinuation(t, request(t, h, "GET", path, nil, 200).Body.Bytes())
	if value.Eligible == nil || !*value.Eligible {
		t.Fatal("newly preferred follow-up invalidated the exact confirmed full explanation")
	}
	// A listener without baseline access still cannot inherit a follow-up.
	follow, err := s.Producer.PrepareListening(editorial.WithListeningHistory(ctx, "alice"), target.Coverage.ID(), "alice", false)
	if err != nil || follow.Candidate.ExplanationKind != domain.ExplanationFollowUp {
		t.Fatal("fixture did not prepare the authorized follow-up", err)
	}
	actorRequest(t, h, "bob", "GET", "/v1/listeners/bob/stations/ai-tech/segments/"+follow.Segment.ID+"/coverage?continuation=1", nil, 404)
}

func TestContinuationEligibilityRejectsExactCompletionFromAnotherDevice(t *testing.T) {
	f := invitedFixture(t)
	station := originalStation(t, f, "community")
	first := creatorPublishRequest(t, f, station, creatorDraftRequest(t, f, station, originalScript("The conversation playing on device one")), "continue-device-first", "style", "community")
	successor := creatorPublishRequest(t, f, station, creatorDraftRequest(t, f, station, originalScript("The held successor conversation")), "continue-device-successor", "style", "community")
	base := "/v1/listeners/" + f.bob.ListenerID + "/stations/" + station.ID
	path := base + "/segments/" + successor.Segment.ID + "/coverage"
	held := decodeContinuation(t, secureRequest(t, f.handler, f.bobCookie, "GET", path+"?continuation=1", nil, 200, nil).Body.Bytes())
	if held.Eligible == nil || !*held.Eligible {
		t.Fatal("device one's held successor was not initially eligible")
	}
	// A second device using the same account completes B while device one is
	// hidden and still holds B behind A. Its exact persisted receipt must own
	// continuation eligibility just as it owns the next ordinary selection.
	secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/listeners/"+f.bob.ListenerID+"/completed", map[string]any{
		"completion_id": "second-device-successor", "station_id": station.ID,
		"publication_id": successor.Publication.ID, "segment_id": successor.Segment.ID, "coverage": successor.Publication.Coverage(),
	}, 200, nil)
	selection := readSelection(t, secureRequest(t, f.handler, f.bobCookie, "GET", base+"/selection", nil, 200, nil).Body.Bytes())
	if selection.Selected == nil || selection.Selected.SegmentID != first.Segment.ID {
		t.Fatalf("ordinary selection did not suppress the completed successor: %+v", selection.Selected)
	}
	continued := decodeContinuation(t, secureRequest(t, f.handler, f.bobCookie, "GET", path+"?continuation=1", nil, 200, nil).Body.Bytes())
	if continued.Eligible == nil || *continued.Eligible || continued.StationCoverage != held.StationCoverage {
		t.Fatalf("held successor completed on another device remained eligible: %+v", continued)
	}
	// Completion suppresses automatic continuation, preserving deliberate
	// historical access and the exact immutable publication association.
	history := decodeContinuation(t, secureRequest(t, f.handler, f.bobCookie, "GET", path, nil, 200, nil).Body.Bytes())
	if history.Eligible != nil || history.StationCoverage != held.StationCoverage {
		t.Fatal("completion changed historical access or association")
	}
}

func TestContinuationEligibilityKeepsSuccessorsOwnAudibleHalfHistory(t *testing.T) {
	ctx := context.Background()
	s, h := setup(t, &heardBoundarySpeech{})
	show := importedShow(t, s, h)
	segment, err := s.Store.Segment(ctx, show.Items[0].SegmentID)
	if err != nil {
		t.Fatal(err)
	}
	asset, err := s.Audio.RenderSegment(ctx, segment, segment.Hosts)
	if err != nil || asset.DurationSeconds != 4.014 {
		t.Fatalf("measured audible-half fixture: %+v %v", asset, err)
	}
	path := "/v1/listeners/alice/stations/" + show.ChannelID
	coveragePath := path + "/segments/" + segment.ID + "/coverage?continuation=1"
	before := decodeContinuation(t, request(t, h, "GET", coveragePath, nil, 200).Body.Bytes())
	if before.Eligible == nil || !*before.Eligible {
		t.Fatal("unheard successor was not initially eligible")
	}
	body := store.ListeningHeartbeat{StationID: &show.ChannelID, Segments: []store.ListeningSegment{{SegmentID: segment.ID}}}
	request(t, h, "POST", "/v1/listeners/alice/sessions/continuing-successor", body, 200)
	s.Now = func() time.Time { return now.Add(2007 * time.Millisecond) }
	body.ListenedMS, body.Segments[0].ListenedMS = 2007, 2007
	request(t, h, "POST", "/v1/listeners/alice/sessions/continuing-successor", body, 200)
	if ordinary := readSelection(t, request(t, h, "GET", path+"/selection", nil, 200).Body.Bytes()); ordinary.Selected != nil {
		t.Fatal("fixture did not cross ordinary selection's audible-half threshold")
	}
	continued := decodeContinuation(t, request(t, h, "GET", coveragePath, nil, 200).Body.Bytes())
	if continued.Eligible == nil || !*continued.Eligible {
		t.Fatal("a delayed continuation read revoked its own audible successor")
	}
	request(t, h, "POST", "/v1/listeners/alice/completed", map[string]any{
		"completion_id": "successor-finished", "station_id": show.ChannelID,
		"publication_id": before.PublicationID, "segment_id": segment.ID, "coverage": before.Coverage,
	}, 200)
	finished := decodeContinuation(t, request(t, h, "GET", coveragePath, nil, 200).Body.Bytes())
	if finished.Eligible == nil || *finished.Eligible {
		t.Fatal("exact completion was treated as the audible-half exemption")
	}
}
