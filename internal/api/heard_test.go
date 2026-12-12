package api_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
)

type heardBoundarySpeech struct{ recordingSpeech }

func (p *heardBoundarySpeech) SynthesizeDialogue(context.Context, providers.DialogueSpeechRequest) (providers.Audio, error) {
	p.calls.Add(1)
	// 4,014 ms in measured 24 kHz PCM: seconds * 1,000 rounds slightly up.
	return providers.Audio{PCM: make([]byte, 4014*48), SampleRate: 24000, Channels: 1}, nil
}

func TestFiniteSelectionAudibleHalfAtExactMeasuredMillisecondBoundary(t *testing.T) {
	s, h := setup(t, &heardBoundarySpeech{})
	show := importedShow(t, s, h)
	segment, err := s.Store.Segment(context.Background(), show.Items[0].SegmentID)
	if err != nil {
		t.Fatal(err)
	}
	asset, err := s.Audio.RenderSegment(context.Background(), segment, segment.Hosts)
	if err != nil || asset.DurationSeconds != 4.014 {
		t.Fatalf("measured boundary fixture: %+v %v", asset, err)
	}
	input := store.ListeningHeartbeat{StationID: &show.ChannelID, Segments: []store.ListeningSegment{{SegmentID: segment.ID}}}
	session := "/v1/listeners/alice/sessions/boundary"
	request(t, h, "POST", session, input, 200)
	for _, ms := range []int64{2006, 2007} {
		s.Now = func() time.Time { return now.Add(time.Duration(ms) * time.Millisecond) }
		input.ListenedMS, input.Segments[0].ListenedMS = ms, ms
		request(t, h, "POST", session, input, 200)
		selection := readSelection(t, request(t, h, "GET", "/v1/listeners/alice/stations/ai-tech/selection", nil, 200).Body.Bytes())
		if (selection.Selected == nil) != (ms == 2007) {
			t.Fatalf("4.014-second recording after %d audible ms: selected=%+v", ms, selection.Selected)
		}
	}
}

func TestFiniteSelectionAudibleHalfUsesExistingRecordingAndAccumulatedTime(t *testing.T) {
	ctx := context.Background()
	speech := &recordingSpeech{}
	s, h := setup(t, speech)
	show := importedShow(t, s, h)
	segment, err := s.Store.Segment(ctx, show.Items[0].SegmentID)
	if err != nil {
		t.Fatal(err)
	}
	asset, err := s.Audio.RenderSegment(ctx, segment, segment.Hosts)
	if err != nil {
		t.Fatal(err)
	}
	durationMS := int64(asset.DurationSeconds * 1000)
	if durationMS <= 0 || durationMS%100 != 0 {
		t.Fatalf("fixture needs an exact percentage in milliseconds: %g seconds", asset.DurationSeconds)
	}
	writer := &readingWriter{}
	s.Producer.Text = writer
	calls := speech.calls.Load()
	for _, tc := range []struct {
		name     string
		percents []int64
		separate bool
		heard    bool
	}{
		{"49 percent", []int64{49}, false, false},
		{"50 percent", []int64{50}, false, true},
		{"51 percent", []int64{51}, false, true},
		// Each snapshot adds real audible time even if the same 30% is replayed.
		{"replay same session", []int64{30, 30}, false, true},
		{"replay across sessions", []int64{30, 30}, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			listener := domain.Hash(tc.name)
			path := "/v1/listeners/" + listener + "/stations/ai-tech/selection"
			elapsed, cumulative := int64(0), int64(0)
			for i, percent := range tc.percents {
				session := "same-occurrence"
				if tc.separate {
					session = domain.Hash(tc.name, time.Duration(i).String())
					cumulative = 0
				}
				s.Now = func() time.Time { return now.Add(time.Duration(elapsed) * time.Millisecond) }
				if i == 0 || tc.separate {
					request(t, h, "POST", "/v1/listeners/"+listener+"/sessions/"+session, store.ListeningHeartbeat{StationID: &show.ChannelID, Segments: []store.ListeningSegment{{SegmentID: segment.ID}}}, 200)
				}
				ms := durationMS * percent / 100
				elapsed, cumulative = elapsed+ms, cumulative+ms
				body := store.ListeningHeartbeat{StationID: &show.ChannelID, ListenedMS: cumulative, Segments: []store.ListeningSegment{{SegmentID: segment.ID, ListenedMS: cumulative}}, Ended: tc.separate}
				request(t, h, "POST", "/v1/listeners/"+listener+"/sessions/"+session, body, 200)
				// Repeated cumulative snapshots must not double-count time.
				request(t, h, "POST", "/v1/listeners/"+listener+"/sessions/"+session, body, 200)
				selected := readSelection(t, request(t, h, "GET", path, nil, 200).Body.Bytes())
				wantHeard := tc.heard && i == len(tc.percents)-1
				if (selected.Selected == nil) != wantHeard {
					t.Fatalf("audible threshold after pass %d: selected=%+v, want heard=%v", i+1, selected.Selected, wantHeard)
				}
			}
			// Audible suppression is a read projection, never a completion write
			// or an input to regular-listener readiness overlap.
			facts, err := s.Store.CompletionFacts(ctx, listener)
			if err != nil || len(facts) != 0 {
				t.Fatalf("audible time manufactured a completion: %+v %v", facts, err)
			}
			heard, err := s.Store.HeardCoverage(ctx, listener, show.ChannelID)
			if err != nil || len(heard) != 0 {
				t.Fatalf("audible threshold leaked into readiness heard union: %+v %v", heard, err)
			}
		})
	}
	for _, known := range []bool{false, true} {
		name := "unknown duration"
		if known {
			name = "missing recording"
		}
		t.Run(name, func(t *testing.T) {
			if known {
				raw, err := json.Marshal(asset)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(s.Audio.Dir, asset.Key+".json"), raw, 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(asset.Path); err != nil {
					t.Fatal(err)
				}
			} else {
				unknown := asset
				unknown.DurationSeconds = 0
				raw, err := json.Marshal(unknown)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(s.Audio.Dir, asset.Key+".json"), raw, 0600); err != nil {
					t.Fatal(err)
				}
			}
			listener := domain.Hash(name)
			s.Now = func() time.Time { return now }
			body := store.ListeningHeartbeat{StationID: &show.ChannelID, Segments: []store.ListeningSegment{{SegmentID: segment.ID}}}
			request(t, h, "POST", "/v1/listeners/"+listener+"/sessions/run", body, 200)
			s.Now = func() time.Time { return now.Add(time.Second) }
			body.ListenedMS, body.Segments[0].ListenedMS = durationMS, durationMS
			request(t, h, "POST", "/v1/listeners/"+listener+"/sessions/run", body, 200)
			selection := readSelection(t, request(t, h, "GET", "/v1/listeners/"+listener+"/stations/ai-tech/selection", nil, 200).Body.Bytes())
			if selection.Selected == nil {
				t.Fatal("unavailable recording duration inferred heard coverage")
			}
		})
	}
	if writer.calls.Load() != 0 || speech.calls.Load() != calls {
		t.Fatal("audible-time selection dispatched writing or speech")
	}
}

func TestFiniteAudibleHalfKeepsExactCreatorCoverageAcrossStyleAndTreatment(t *testing.T) {
	f := invitedFixture(t)
	station := originalStation(t, f, "community")
	draft := creatorDraftRequest(t, f, station, originalScript("An exact audible coverage"))
	first := creatorPublishRequest(t, f, station, draft, "first-audible", "style", "community")
	speech := &recordingSpeech{}
	f.server.Audio.Speech = speech
	asset, err := f.server.Audio.RenderSegment(context.Background(), first.Segment, first.Segment.Hosts)
	if err != nil {
		t.Fatal(err)
	}
	ms := int64(asset.DurationSeconds * 1000 * .6)
	session := "/v1/listeners/" + f.bob.ListenerID + "/sessions/audible"
	body := store.ListeningHeartbeat{StationID: &station.ID, Segments: []store.ListeningSegment{{SegmentID: first.Segment.ID}}}
	secureRequest(t, f.handler, f.bobCookie, "POST", session, body, 200, nil)
	f.server.Now = func() time.Time { return now.Add(time.Duration(ms) * time.Millisecond) }
	body.ListenedMS, body.Segments[0].ListenedMS = ms, ms
	secureRequest(t, f.handler, f.bobCookie, "POST", session, body, 200, nil)

	// The newly published script has no audible time or recording. Another
	// segment of its exact coverage already crossed the threshold.
	draft.Content.Turns[0].Text = "A restyled explanation of exactly the same reported development."
	w := secureRequest(t, f.handler, f.aliceCookie, "PATCH", "/v1/channels/"+station.ID+"/drafts/"+draft.ID, map[string]any{"revision": draft.Revision, "content": draft.Content}, 200, nil)
	if err := json.Unmarshal(w.Body.Bytes(), &draft); err != nil {
		t.Fatal(err)
	}
	style := creatorPublishRequest(t, f, station, draft, "audible-style", "style", "community")
	path := "/v1/listeners/" + f.bob.ListenerID + "/stations/" + station.ID + "/selection"
	selection := readSelection(t, secureRequest(t, f.handler, f.bobCookie, "GET", path, nil, 200, nil).Body.Bytes())
	if selection.Selected != nil || first.Publication.Coverage() != style.Publication.Coverage() {
		t.Fatalf("another segment's heard coverage reopened after style edit: %+v", selection.Selected)
	}
	// A different treatment of this same story must remain unheard.
	draft.Content.Turns[0].Text = "A different treatment of the same story preserves its reporting development."
	w = secureRequest(t, f.handler, f.aliceCookie, "PATCH", "/v1/channels/"+station.ID+"/drafts/"+draft.ID, map[string]any{"revision": draft.Revision, "content": draft.Content}, 200, nil)
	if err := json.Unmarshal(w.Body.Bytes(), &draft); err != nil {
		t.Fatal(err)
	}
	treatment := creatorPublishRequest(t, f, station, draft, "audible-treatment", "treatment", "community")
	selection = readSelection(t, secureRequest(t, f.handler, f.bobCookie, "GET", path, nil, 200, nil).Body.Bytes())
	if selection.Selected == nil || selection.Selected.CoverageID != treatment.Publication.Coverage().ID() || selection.Selected.StoryID != first.Segment.StoryID || treatment.Publication.Coverage() == first.Publication.Coverage() {
		t.Fatalf("audible time suppressed another coverage of the same story: %+v", selection.Selected)
	}
	otherPath := "/v1/listeners/" + f.alice.ListenerID + "/stations/" + station.ID + "/selection"
	if readSelection(t, secureRequest(t, f.handler, f.aliceCookie, "GET", otherPath, nil, 200, nil).Body.Bytes()).Selected == nil {
		t.Fatal("another listener's audible time leaked into selection")
	}
}

func TestFinitePreparationAndStatusUseCurrentOlderProjection(t *testing.T) {
	s, h := setup(t, testSpeech{})
	f, _, _ := finitePreparationFixture(t, s, 20)
	f.finishReview()
	f.finishSpeech()
	importFinitePreparationReport(t, s)
	s.Workflows = &fixtureWorkflows{}
	path := "/v1/listeners/alice/stations/ai-tech"
	selected := readSelection(t, request(t, h, "GET", path+"/selection", nil, 200).Body.Bytes()).Selected
	var pending preparationEnvelope
	w := request(t, h, "POST", path+"/prepare", map[string]any{"expected_coverage_id": selected.CoverageID}, 202)
	if err := json.Unmarshal(w.Body.Bytes(), &pending); err != nil {
		t.Fatal(err)
	}
	operation, err := s.Store.Workflow(context.Background(), pending.Preparation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if result := runStationWorkflow(t, s, operation); result.State != "ready" {
		t.Fatalf("local fixture preparation failed: %+v", result)
	}
	for _, tc := range []struct {
		name  string
		at    time.Time
		older bool
	}{
		{"fresh", selected.FirstEligibleAt.Add(domain.FreshWindow - time.Nanosecond), false},
		{"boundary", selected.FirstEligibleAt.Add(domain.FreshWindow), true},
		{"older", selected.FirstEligibleAt.Add(48 * time.Hour), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s.Now = func() time.Time { return tc.at }
			for _, w := range []struct {
				kind string
				data []byte
			}{
				{"status", request(t, h, "GET", pending.Preparation.StatusURL, nil, 200).Body.Bytes()},
				{"prepare", request(t, h, "POST", path+"/prepare", map[string]any{"expected_coverage_id": selected.CoverageID}, 200).Body.Bytes()},
			} {
				var prepared editorial.ListeningPrepared
				if err := json.Unmarshal(w.data, &prepared); err != nil {
					t.Fatal(err)
				}
				selection := readSelection(t, request(t, h, "GET", path+"/selection", nil, 200).Body.Bytes())
				if selection.Selected == nil || prepared.Candidate.Older != tc.older || prepared.Candidate.Older != selection.Selected.Older || !prepared.Candidate.FirstEligibleAt.Equal(selected.FirstEligibleAt) {
					t.Fatalf("%s older projection: candidate=%+v selected=%+v", w.kind, prepared.Candidate, selection.Selected)
				}
				if prepared.Show.Items[0].Selection != nil && prepared.Show.Items[0].Selection.AgeHours >= 24 {
					t.Fatal("response age projection rewrote the published selection snapshot")
				}
			}
		})
	}
	if f.dialogue.Load() != 1 || f.review.Load() != 1 || f.speech.Load() != 1 {
		t.Fatal("older projection regenerated a historical publication")
	}
}
