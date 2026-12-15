package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/api"
	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

func cachedFrameTarget(t *testing.T, s *api.Server, material bool, storyIDs ...string) domain.FrameTarget {
	t.Helper()
	station := s.Producer.SnapshotChannel()
	stories, err := s.Store.Stories(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var events []domain.Story
	for _, story := range stories {
		if !domain.SharedReporting(story) {
			continue
		}
		if len(storyIDs) == 0 {
			events = append(events, story)
			break
		}
		for _, id := range storyIDs {
			if story.ID == id {
				events = append(events, story)
			}
		}
	}
	if len(events) == 0 {
		t.Fatal("missing fixture event")
	}
	target := domain.FrameTarget{Frame: domain.StoryFrame{ID: "cached-frame", StationID: station.ID, AcquisitionScope: events[0].AcquisitionScope, Question: "What happened to the fictional control?"}, Story: events[0], PromisedPoints: []string{"current fictional outcome"}, OrientationPoints: []string{"original fictional question"}}
	target.Story.Sources = nil
	for _, event := range events {
		member := domain.FrameMember{StoryID: event.ID, Development: event.Development(), EvidenceRevision: event.Version, AcquisitionScope: event.AcquisitionScope, Relationship: "fictional ongoing outcome"}
		for _, report := range event.Sources {
			member.ReportIDs = append(member.ReportIDs, report.ID)
			target.Story.Sources = append(target.Story.Sources, report)
		}
		target.Frame.Members = append(target.Frame.Members, member)
	}
	target.EvidenceHash = domain.JSONHash(target.Story.Sources)
	target, err = s.Store.ApproveFrameTarget(context.Background(), target, material, station.SettingsVersion, "alice", false, now)
	if err != nil {
		t.Fatal(err)
	}
	return target
}

type historyFrameWriter struct {
	citation string
}

func (*historyFrameWriter) Info() providers.Info {
	return providers.Info{Name: "fictional-history-fixture", Mode: "generated", Model: "fixture"}
}

func (w *historyFrameWriter) GenerateJSON(_ context.Context, r providers.JSONRequest) (json.RawMessage, error) {
	if r.Task == "editorial_review" {
		return json.RawMessage(`{"approved":true,"issues":[]}`), nil
	}
	if r.Task != "dialogue" {
		return nil, fmt.Errorf("unexpected fixture task %s", r.Task)
	}
	return json.Marshal(providers.Dialogue{Format: domain.FormatDiscussion, Turns: []domain.Turn{{HostID: "mara", Kind: "fact", Text: "An attributed fictional current result.", SourceIDs: []string{w.citation}}, {HostID: "jules", Kind: "commentary", Text: "An earlier fictional comparison supplies context.", SourceIDs: []string{}}}})
}

func TestStorylineHistoryOnlyCitationsAndCopiesPreserveFrozenBodies(t *testing.T) {
	ctx := context.Background()
	s, h := setup(t, testSpeech{})
	sources, topics := stationCatalog(t, s)
	main := domain.Article{URL: "https://example.com/current-control", Publisher: sources[0].Name, Title: "Fictional AI control evaluation", Excerpt: "D1 frozen original evaluation body.", PublishedAt: now.Add(-time.Hour)}
	old := domain.Article{URL: "https://example.com/earlier-control", Publisher: sources[0].Name, Title: "Distinct fictional related control", Excerpt: "History-only frozen comparison body.", PublishedAt: now.Add(-2 * time.Hour)}
	importStationReports(t, s, sources[0], []domain.Article{main, old})
	stories, _ := s.Store.Stories(ctx)
	var mainStory, oldStory domain.Story
	for _, story := range stories {
		if story.Title == main.Title {
			mainStory = story
		} else if story.Title == old.Title {
			oldStory = story
		}
	}
	if mainStory.ID == "" || oldStory.ID == "" || mainStory.ID == oldStory.ID {
		t.Fatal("fixture must retain two distinct events")
	}
	station := s.Producer.SnapshotChannel()
	d1 := cachedFrameTarget(t, s, false, mainStory.ID, oldStory.ID)
	s.Producer.Text = &historyFrameWriter{citation: mainStory.Sources[0].ID}
	first, err := s.Producer.PrepareListening(ctx, d1.Coverage.ID(), "alice", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Store.CompletePublication(ctx, "alice", "alice", false, domain.ExactCompletion{CompletionID: "history-baseline", StationID: station.ID, PublicationID: first.Candidate.PublicationID, SegmentID: first.Segment.ID, Coverage: d1.Coverage}, now); err != nil {
		t.Fatal(err)
	}
	main.Excerpt, main.PublishedAt = "D2 frozen intermediate evaluation body.", now.Add(-2*time.Minute)
	importStationReports(t, s, sources[0], []domain.Article{main})
	cachedFrameTarget(t, s, true, mainStory.ID)
	main.Excerpt, main.PublishedAt = "D3 frozen current evaluation body.", now.Add(-time.Minute)
	importStationReports(t, s, sources[0], []domain.Article{main})
	d3 := cachedFrameTarget(t, s, true, mainStory.ID)
	oldID, mainID := oldStory.Sources[0].ID, mainStory.Sources[0].ID
	s.Producer.Text = &historyFrameWriter{citation: oldID}
	prepared, err := s.Producer.PrepareListening(ctx, d3.Coverage.ID(), "alice", false)
	if err != nil || prepared.Candidate.ExplanationKind != domain.ExplanationFollowUp {
		t.Fatalf("history-only cited follow-up: %v", err)
	}
	assertBodies := func(values []domain.Article, want map[string][]string) {
		t.Helper()
		for id, bodies := range want {
			for _, body := range bodies {
				found := false
				for _, report := range values {
					found = found || report.ID == id && report.Excerpt == body
				}
				if !found {
					t.Fatalf("missing frozen report %s body %q in %+v", id, body, values)
				}
			}
		}
	}
	wantHistory := map[string][]string{mainID: {"D1 frozen original evaluation body.", "D2 frozen intermediate evaluation body."}, oldID: {old.Excerpt}}
	assertSegment := func(segment domain.Segment) {
		t.Helper()
		if len(segment.ReportIDs) != 1 || segment.ReportIDs[0] != mainID || len(segment.ReportSources()) != 1 || segment.ReportSources()[0].Excerpt != main.Excerpt {
			t.Fatal("context citations expanded current reporting coverage", segment)
		}
		assertBodies(segment.Sources, map[string][]string{mainID: {main.Excerpt}, oldID: {old.Excerpt}})
		var history []domain.Article
		for _, memory := range segment.Memories {
			history = append(history, memory.Sources...)
		}
		assertBodies(history, wantHistory)
	}
	assertSegment(prepared.Segment)
	// Sources are served inside the same protected transcript/story projection.
	transcript := actorRequest(t, h, "alice", "GET", "/v1/segments/"+prepared.Segment.ID, nil, 200)
	var read domain.Segment
	if err = json.Unmarshal(transcript.Body.Bytes(), &read); err != nil {
		t.Fatal(err)
	}
	assertSegment(read)
	actorRequest(t, h, "bob", "GET", "/v1/segments/"+prepared.Segment.ID, nil, 404)
	storyRead := actorRequest(t, h, "alice", "GET", "/v1/stories/"+d3.Frame.ID, nil, 200)
	var view struct {
		Segments []domain.Segment `json:"segments"`
	}
	if err = json.Unmarshal(storyRead.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, segment := range view.Segments {
		if segment.ID == prepared.Segment.ID {
			found = true
			assertSegment(segment)
		}
	}
	if !found {
		t.Fatal("authorized story source view omitted the exact follow-up")
	}
	denied := actorRequest(t, h, "bob", "GET", "/v1/stories/"+d3.Frame.ID, nil, 200)
	if err = json.Unmarshal(denied.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	for _, segment := range view.Segments {
		if segment.ID == prepared.Segment.ID {
			t.Fatal("unheard reader received history-only cited follow-up sources")
		}
	}
	for _, actor := range []string{"alice", "bob"} {
		copyStation := newStation(t, h, actor, "private", "History copy", []string{sources[0].ID}, []string{topics["Research"].ID})
		copyStation.PublicationMode = domain.PublicationManual
		copyStation, err = s.Store.SaveChannel(ctx, copyStation, copyStation.SettingsVersion)
		if err != nil {
			t.Fatal(err)
		}
		want := 201
		if actor == "bob" {
			want = 404
		}
		response := actorRequest(t, h, actor, "POST", "/v1/channels/"+copyStation.ID+"/drafts", map[string]string{"from_segment_id": prepared.Segment.ID}, want)
		if actor == "alice" {
			var draft domain.CreatorDraft
			if err = json.Unmarshal(response.Body.Bytes(), &draft); err != nil {
				t.Fatal(err)
			}
			assertBodies(draft.Evidence, wantHistory)
			assertBodies(draft.Evidence, map[string][]string{mainID: {main.Excerpt}})
			if len(draft.Evidence) != 4 || draft.Origin != domain.OriginCreator {
				t.Fatal("authored copy lost distinct revisions or duplicated identical snapshots", draft)
			}
			actorRequest(t, h, "bob", "GET", "/v1/channels/"+copyStation.ID+"/drafts/"+draft.ID, nil, 404)
		}
	}
	service, err := auth.New(s.Store, secureOrigin)
	if err != nil {
		t.Fatal(err)
	}
	service.Now = func() time.Time { return now }
	alice, err := service.CreateAccount(ctx, "HistoryAuthor", "listener", "alice")
	if err != nil {
		t.Fatal(err)
	}
	bob, err := service.CreateAccount(ctx, "UnheardReader", "listener", "bob")
	if err != nil {
		t.Fatal(err)
	}
	s.Auth = service
	h = s.Handler()
	for _, account := range []auth.Account{alice, bob} {
		cookie := loginCookie(t, s, h, account)
		want := 200
		if account.ListenerID == "bob" {
			want = 404
		}
		response := secureRequest(t, h, cookie, "GET", "/v1/segments/"+prepared.Segment.ID, nil, want, map[string]string{"X-FinalFM-Listener": "alice"})
		if want == 200 {
			if err = json.Unmarshal(response.Body.Bytes(), &read); err != nil {
				t.Fatal(err)
			}
			assertSegment(read)
		}
		response = secureRequest(t, h, cookie, "GET", "/v1/stories/"+d3.Frame.ID, nil, 200, nil)
		if err = json.Unmarshal(response.Body.Bytes(), &view); err != nil {
			t.Fatal(err)
		}
		found := false
		for _, segment := range view.Segments {
			if segment.ID == prepared.Segment.ID {
				found = true
				assertSegment(segment)
			}
		}
		if found != (account.ListenerID == "alice") {
			t.Fatal("authenticated story source view ignored follow-up prerequisites")
		}
		channels, err := s.Store.Channels(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, channel := range channels {
			if channel.OwnerID == account.ListenerID && channel.ManualPublication() {
				status := 201
				if account.ListenerID == "bob" {
					status = 404
				}
				response := secureRequest(t, h, cookie, "POST", "/v1/channels/"+channel.ID+"/drafts", map[string]string{"from_segment_id": prepared.Segment.ID}, status, nil)
				if status == 201 {
					var draft domain.CreatorDraft
					if err = json.Unmarshal(response.Body.Bytes(), &draft); err != nil {
						t.Fatal(err)
					}
					assertBodies(draft.Evidence, wantHistory)
					secureRequest(t, h, loginCookie(t, s, h, bob), "GET", "/v1/channels/"+channel.ID+"/drafts/"+draft.ID, nil, 404, nil)
				}
			}
		}
	}
}

func freezeCachedFrame(t *testing.T, s *api.Server, target domain.FrameTarget, kind string, baseline *domain.FrameTarget) domain.Segment {
	t.Helper()
	station := s.Producer.SnapshotChannel()
	explanation := domain.FrameExplanation{Kind: kind, DeliveredPoints: append(append([]string{}, target.PromisedPoints...), target.OrientationPoints...)}
	if baseline != nil {
		explanation.Baselines = []domain.FrameBaseline{{Coverage: baseline.Coverage, Sequence: baseline.Sequence, ProvedPoints: baseline.OrientationPoints}}
	}
	identity := domain.FramePreparationKey(target, explanation, "fixture", "fixture", "fixture")
	segment := domain.Segment{ID: domain.Hash("segment", identity), CacheKey: identity, ChannelID: station.ID, StoryID: target.Frame.ID, StoryVersion: target.Story.Version, DevelopmentVersion: target.Sequence, Origin: domain.OriginFrame, Title: "Fictional cached frame", Format: domain.FormatDiscussion, Hosts: station.Hosts, Sources: target.Story.Sources, Turns: []domain.Turn{{HostID: station.Hosts[0].ID, Text: "A fictional bounded current explanation."}}, CreatedAt: now}
	coverage := target.StationCoverage()
	coverage.SegmentID = segment.ID
	coverage.PublicationID = domain.AutomaticPublicationID(station.ID, segment.ID)
	coverage.AssociatedAt = now
	show := domain.Show{ID: domain.Hash("cached-frame-show", identity), ChannelID: station.ID, Hosts: station.Hosts, CreatedAt: now, Items: []domain.ShowItem{{SegmentID: segment.ID, StoryID: segment.StoryID, Coverage: &coverage}}}
	variant := domain.FrameVariant{ID: domain.Hash("cached-frame-variant", identity), TargetID: target.ID(), PreparationID: identity, Explanation: explanation, SegmentID: segment.ID, SettingsVersion: station.SettingsVersion}
	if baseline != nil {
		variant.ContextTargetIDs = []string{baseline.ID()}
	}
	if err := s.Store.SaveFrameVariant(context.Background(), variant, show, []domain.Segment{segment}, station.SettingsVersion, "alice", false); err != nil {
		t.Fatal(err)
	}
	return segment
}

func TestStorylineCachedTranscriptAudioRequiresAcceptedBaseline(t *testing.T) {
	s, h := setup(t, testSpeech{})
	sources, _ := stationCatalog(t, s)
	report := domain.Article{URL: "https://example.com/frame-cached", Publisher: sources[0].Name, Title: "Fictional AI control measured outcome", Excerpt: "A fictional control blocks one measured misuse.", PublishedAt: now.Add(-time.Hour)}
	importStationReports(t, s, sources[0], []domain.Article{report})
	d1 := cachedFrameTarget(t, s, false)
	first := freezeCachedFrame(t, s, d1, domain.ExplanationFull, nil)
	association, err := s.Store.StationCoverage(context.Background(), d1.Coverage.StationID, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Store.CompletePublication(context.Background(), "alice", "alice", false, domain.ExactCompletion{CompletionID: "cached-baseline", StationID: association.StationID, PublicationID: association.PublicationID, SegmentID: first.ID, Coverage: association.Coverage}, now); err != nil {
		t.Fatal(err)
	}
	report.Excerpt = "The fictional control now limits access after an independently reported bypass."
	report.PublishedAt = now.Add(-time.Minute)
	importStationReports(t, s, sources[0], []domain.Article{report})
	d2 := cachedFrameTarget(t, s, true)
	if d2.Sequence != 2 {
		t.Fatal("fixture did not approve a second development")
	}
	follow := freezeCachedFrame(t, s, d2, domain.ExplanationFollowUp, &d1)
	actorRequest(t, h, "alice", http.MethodPost, "/v1/segments/"+follow.ID+"/audio", map[string]any{}, 200)
	for _, actor := range []string{"alice", "bob"} {
		want := 200
		if actor == "bob" {
			want = 404
		}
		actorRequest(t, h, actor, http.MethodGet, "/v1/segments/"+follow.ID, nil, want)
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			r := httptest.NewRequest(method, "http://127.0.0.1:8768/v1/segments/"+follow.ID+"/audio?listener="+actor, nil)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != want {
				t.Fatalf("%s cached audio for %s: %d %s", method, actor, w.Code, w.Body.String())
			}
		}
		r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8768/v1/segments/"+follow.ID+"/audio?listener="+actor, nil)
		r.Header.Set("Range", "bytes=0-43")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		rangeWant := want
		if actor == "alice" {
			rangeWant = 206
		}
		if w.Code != rangeWant {
			t.Fatalf("range for %s: %d", actor, w.Code)
		}
	}
}
