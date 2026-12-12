package editorial_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
)

func saveLengthPolicy(t *testing.T, db *store.Store, mode string) {
	t.Helper()
	settings, err := db.DeveloperSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.SaveDeveloperSettings(context.Background(), domain.DeveloperSettingsPatch{Revision: settings.Revision, StoryLength: &mode}, "", true, now); err != nil {
		t.Fatal(err)
	}
}

func firstLengthCandidate(t *testing.T, p *editorial.Producer) editorial.ListeningCandidate {
	t.Helper()
	pool, err := p.ListeningPool(context.Background(), "", false, now)
	if err != nil || len(pool) != 1 {
		t.Fatalf("expected one eligible story: %d, %v", len(pool), err)
	}
	return pool[0]
}

func TestDeveloperLengthWritingRequestAndStoredReason(t *testing.T) {
	for _, tc := range []struct {
		mode, depth, cap string
		ceiling          int
	}{
		{"normal", "standard", "evidence", 400},
		{"short", "brief", "developer", 180},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			db, p := setup(t)
			channel := p.SnapshotChannel()
			policy := channel.CurationSettings()
			policy.PreferredDepth = "standard"
			channel.Curation = &policy
			channel, err := db.SaveChannel(context.Background(), channel, channel.SettingsVersion)
			if err != nil {
				t.Fatal(err)
			}
			p.SetChannel(channel)
			probe := &explanationProbe{}
			p.Text = probe
			report := source("length", "A fictional regulator tests a model")
			report.Excerpt = lengthEvidence(200)
			importAll(t, db, report)
			saveLengthPolicy(t, db, tc.mode)
			candidate := firstLengthCandidate(t, p)
			prepared, err := p.PrepareListening(context.Background(), candidate.CoverageID, "", false)
			if err != nil {
				t.Fatal(err)
			}
			if len(probe.requests) != 2 {
				t.Fatal("writing did not receive an editorial review", len(probe.requests))
			}
			brief := probe.requests[0].Input.(providers.Brief)
			if brief.MaxWords != tc.ceiling || brief.Channel.CurationSettings().PreferredDepth != tc.depth || !strings.Contains(probe.requests[0].Instructions, "Station depth: "+strings.ToUpper(tc.depth[:1])+tc.depth[1:]+":") {
				t.Fatal("effective writing cap or depth was omitted", brief.MaxWords, brief.Channel.CurationSettings(), probe.requests[0].Instructions)
			}
			length := prepared.Segment.Length
			if length == nil || length.Depth != tc.depth || length.WordCeiling != tc.ceiling || length.Cap != tc.cap || length.EvidenceChars != utf8.RuneCountInString(report.Excerpt)-1 {
				t.Fatalf("incorrect length record: %+v", length)
			}
			words := 0
			for _, turn := range prepared.Segment.Turns {
				words += len(strings.Fields(turn.Text))
			}
			if length.Words != words || !strings.Contains(length.Reason, "up to "+fmt.Sprint(tc.ceiling)+" words") || length.Evidence != "normal" || length.LongForm != "not_permitted" {
				t.Fatalf("reason or generated-word count differs: %+v", length)
			}
			saved, err := db.Segment(context.Background(), prepared.Segment.ID)
			if err != nil || !reflect.DeepEqual(saved.Length, length) {
				t.Fatal("length record did not persist with the exact segment", saved.Length, err)
			}
			encoded, _ := json.Marshal(saved)
			if !strings.Contains(string(encoded), `"length":{"depth":`) {
				t.Fatal("length record is absent from existing segment JSON", string(encoded))
			}
		})
	}
}

type lengthPublicationFailureStore struct {
	*store.Store
	fail     bool
	captured []domain.Segment
}

func (s *lengthPublicationFailureStore) CacheReviewedSegment(ctx context.Context, segment domain.Segment) error {
	s.captured = append(s.captured, segment)
	return s.Store.CacheReviewedSegment(ctx, segment)
}

func (s *lengthPublicationFailureStore) PublishPrepared(ctx context.Context, show domain.Show, segments []domain.Segment, expected int, actor string, admin bool) error {
	if s.fail {
		return errors.New("fixture publication unavailable")
	}
	return s.Store.PublishPrepared(ctx, show, segments, expected, actor, admin)
}

func TestDeveloperLengthPrivateCacheChangesCapAndPreservesPublishedHistory(t *testing.T) {
	db, p := setup(t)
	probe := &explanationProbe{}
	p.Text = probe
	wrapped := &lengthPublicationFailureStore{Store: db, fail: true}
	p.Store = wrapped
	report := source("cached-length", "A fictional model receives a deployment review")
	report.Excerpt = lengthEvidence(250)
	importAll(t, db, report)
	candidate := firstLengthCandidate(t, p)
	if _, err := p.PrepareListening(context.Background(), candidate.CoverageID, "", false); err == nil {
		t.Fatal("fixture failed to retain a private reviewed cache")
	}
	if len(wrapped.captured) != 1 || len(probe.requests) != 2 {
		t.Fatal("private fixture did not write/review exactly once")
	}
	original := wrapped.captured[0]
	if _, err := p.PrepareListening(context.Background(), candidate.CoverageID, "", false); err == nil || len(wrapped.captured) != 1 || len(probe.requests) != 2 {
		t.Fatal("an unchanged private script was repurchased")
	}
	identity := p.Fingerprint()
	saveLengthPolicy(t, db, "short")
	if p.Fingerprint() == identity {
		t.Fatal("effective cap did not reach the producer identity")
	}
	wrapped.fail = false
	prepared, err := p.PrepareListening(context.Background(), candidate.CoverageID, "", false)
	if err != nil || len(wrapped.captured) != 2 || len(probe.requests) != 4 {
		t.Fatal("another cap reused a private script", err, len(wrapped.captured), len(probe.requests))
	}
	if prepared.Segment.CacheKey == original.CacheKey || prepared.Segment.ID == original.ID || original.Length.WordCeiling != 500 || prepared.Segment.Length.WordCeiling != 180 {
		t.Fatal("private script identity did not pin its cap", original, prepared.Segment)
	}
	old, err := db.CachedSegment(context.Background(), original.CacheKey)
	if err != nil || !reflect.DeepEqual(old.Length, original.Length) {
		t.Fatal("cap change overwrote prior cached writing", old.Length, err)
	}
	saveLengthPolicy(t, db, "normal")
	again, err := p.PrepareListening(context.Background(), candidate.CoverageID, "", false)
	if err != nil || again.Segment.ID != prepared.Segment.ID || len(probe.requests) != 4 || !reflect.DeepEqual(again.Segment.Length, prepared.Segment.Length) {
		t.Fatal("cap save rewrote an immutable published story", err)
	}
}

type oversizedLengthWriter struct {
	generated
	words int
}

func (w *oversizedLengthWriter) GenerateJSON(ctx context.Context, request providers.JSONRequest) (json.RawMessage, error) {
	if request.Task != "dialogue" {
		return w.generated.GenerateJSON(ctx, request)
	}
	w.calls++
	if _, drafting := request.Input.(providers.Brief); !drafting {
		var revision struct {
			Draft providers.Dialogue `json:"draft"`
		}
		raw, _ := json.Marshal(request.Input)
		_ = json.Unmarshal(raw, &revision)
		return json.Marshal(revision.Draft)
	}
	brief := request.Input.(providers.Brief)
	return json.Marshal(providers.Dialogue{Turns: []domain.Turn{
		{HostID: brief.Channel.Hosts[0].ID, Kind: "fact", Text: strings.Repeat("word ", w.words-2), SourceIDs: []string{brief.Story.Sources[0].ID}},
		{HostID: brief.Channel.Hosts[1].ID, Kind: "commentary", Text: "Two words."},
	}})
}

func TestDeveloperLengthShortCeilingRejectsOversizedWritingBeforeReview(t *testing.T) {
	db, p := setup(t)
	w := &oversizedLengthWriter{words: 181}
	p.Text = w
	importAll(t, db, source("overlength", "A fictional model test examines safety limits"))
	saveLengthPolicy(t, db, "short")
	candidate := firstLengthCandidate(t, p)
	if _, err := p.PrepareListening(context.Background(), candidate.CoverageID, "", false); err == nil || !strings.Contains(err.Error(), "word budget") || w.calls != 2 {
		t.Fatal("oversized short writing reached review or publication", err, w.calls)
	}
	if _, err := db.LatestShow(context.Background(), p.SnapshotChannel().ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("oversized writing became a show", err)
	}
}

func TestDeveloperLengthJobKeepsPinnedCapAcrossSave(t *testing.T) {
	db, p := setup(t)
	probe := &explanationProbe{}
	p.Text = probe
	report := source("pinned-length", "A fictional evaluation publishes a model report")
	report.Excerpt = lengthEvidence(200)
	importAll(t, db, report)
	ctx, err := p.PinDeveloperSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	saveLengthPolicy(t, db, "short")
	candidate := firstLengthCandidate(t, p)
	prepared, err := p.PrepareListening(ctx, candidate.CoverageID, "", false)
	if err != nil || prepared.Segment.Length == nil || prepared.Segment.Length.WordCeiling != 400 || probe.requests[0].Input.(providers.Brief).MaxWords != 400 {
		t.Fatal("saved cap changed an already pinned job's request", prepared.Segment.Length, err)
	}
	if p.LengthFingerprint(ctx) != "" || p.LengthFingerprint(context.Background()) == "" {
		t.Fatal("old and new jobs did not retain their respective caps")
	}
}

// Older immutable segments omit length; no read or startup fabricates it.
func TestDeveloperLengthLegacySegmentJSONStaysUnchanged(t *testing.T) {
	segment := domain.Segment{ID: "older", CreatedAt: time.Date(2026, 10, 14, 0, 0, 0, 0, time.UTC)}
	encoded, err := json.Marshal(segment)
	if err != nil || strings.Contains(string(encoded), `"length"`) {
		t.Fatal("historical JSON acquired a fabricated length reason", string(encoded), err)
	}
}

type lengthFrameProbe struct {
	storylineWriter
	requests []providers.JSONRequest
}

func (p *lengthFrameProbe) GenerateJSON(ctx context.Context, request providers.JSONRequest) (json.RawMessage, error) {
	p.requests = append(p.requests, request)
	return p.storylineWriter.GenerateJSON(ctx, request)
}

func TestDeveloperLengthFrameRequestIdentityAndStoredRecord(t *testing.T) {
	ctx := context.Background()
	db, p := setup(t)
	probe := &lengthFrameProbe{}
	p.Text = probe
	reports := []domain.Article{source("length-frame-a", "Atlas describes fictional model misuse controls"), source("length-frame-b", "Boreal explains independent security defenses")}
	for i := range reports {
		reports[i].Excerpt = lengthEvidence(150)
	}
	importAll(t, db, reports...)
	target := approvedFixtureFrame(t, db, p.SnapshotChannel(), "length-frame", false, now.Add(-time.Hour))
	pool, err := p.ListeningPool(ctx, "alice", false, now)
	if err != nil || len(pool) != 1 || pool[0].PreparationID == "" {
		t.Fatal("no frame preparation identity", pool, err)
	}
	normal := pool[0].PreparationID
	saveLengthPolicy(t, db, "short")
	pool, err = p.ListeningPool(ctx, "alice", false, now)
	if err != nil || len(pool) != 1 || pool[0].PreparationID == normal {
		t.Fatal("frame cap save did not change its preparation identity", pool, err)
	}
	prepared, err := p.PrepareListening(ctx, target.Coverage.ID(), "alice", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(probe.requests) != 2 || !strings.Contains(probe.requests[0].Instructions, "Station depth: Brief:") {
		t.Fatal("frame writer or review missed effective brief depth", probe.requests)
	}
	raw, _ := json.Marshal(probe.requests[0].Input)
	var input struct {
		MaxWords int            `json:"max_words"`
		Channel  domain.Channel `json:"channel"`
	}
	if err = json.Unmarshal(raw, &input); err != nil || input.MaxWords != 180 || input.Channel.CurationSettings().PreferredDepth != "brief" {
		t.Fatal("frame input retained another effective cap", string(raw), err)
	}
	length := prepared.Segment.Length
	if length == nil || length.Depth != "brief" || length.WordCeiling != 180 || length.Cap != "developer" || !strings.Contains(length.Reason, "reporting") {
		t.Fatalf("frame length record omitted actual input: %+v", length)
	}
	saved, err := db.Segment(ctx, prepared.Segment.ID)
	if err != nil || !reflect.DeepEqual(saved.Length, length) {
		t.Fatal("frame length did not persist", saved.Length, err)
	}
}

func lengthEvidence(count int) string {
	words := make([]string, count)
	for i := range words {
		words[i] = fmt.Sprintf("evidence%d", i)
	}
	return strings.Join(words, " ") + "."
}
