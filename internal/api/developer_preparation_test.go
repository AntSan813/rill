package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/editorial/limits"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

var developerPreparationAt = time.Date(2026, 10, 15, 12, 0, 0, 0, time.UTC)

type developerPreparationWriter struct {
	writes, reviews atomic.Int32
	background      atomic.Bool
	started         chan struct{}
	canceled        chan struct{}
	release         <-chan struct{}
	once            sync.Once
	cancelOnce      sync.Once
}

func (*developerPreparationWriter) Info() providers.Info {
	return providers.Info{Name: "local-developer-writer", Mode: "generated"}
}

func (p *developerPreparationWriter) GenerateJSON(ctx context.Context, request providers.JSONRequest) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch request.Task {
	case "story_judge":
		return json.RawMessage(`{"fit":true,"weight":"segment","kind":"news","reason":"A substantive fictional report."}`), nil
	case "dialogue":
		p.writes.Add(1)
		p.background.Store(usage.IsBackground(ctx))
		if p.started != nil {
			p.once.Do(func() { close(p.started) })
		}
		if p.release != nil {
			select {
			case <-ctx.Done():
				if p.canceled != nil {
					p.cancelOnce.Do(func() { close(p.canceled) })
				}
				return nil, ctx.Err()
			case <-p.release:
			}
		}
		return (providers.Preview{}).GenerateJSON(ctx, request)
	case "editorial_review":
		p.reviews.Add(1)
		return json.RawMessage(`{"approved":true,"issues":[]}`), nil
	case "story_frame":
		return json.RawMessage(`{"group":false}`), nil
	default:
		return nil, errors.New("unexpected local developer fixture task")
	}
}

type developerPreparationSpeech struct {
	calls      atomic.Int32
	background atomic.Bool
}

func (*developerPreparationSpeech) Info() providers.Info {
	return providers.Info{Name: "local-developer-speech", Mode: "generated"}
}
func (p *developerPreparationSpeech) Synthesize(ctx context.Context, _ providers.SpeechRequest) (providers.Audio, error) {
	return p.synthesize(ctx)
}
func (p *developerPreparationSpeech) SynthesizeDialogue(ctx context.Context, _ providers.DialogueSpeechRequest) (providers.Audio, error) {
	return p.synthesize(ctx)
}
func (p *developerPreparationSpeech) synthesize(ctx context.Context) (providers.Audio, error) {
	if err := ctx.Err(); err != nil {
		return providers.Audio{}, err
	}
	p.calls.Add(1)
	p.background.Store(usage.IsBackground(ctx))
	return providers.Audio{PCM: make([]byte, 4800), SampleRate: 24000, Channels: 1}, nil
}

func developerPreparationFixture(t testing.TB, databasePath ...string) (*Server, *developerPreparationWriter, *developerPreparationSpeech) {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "ahead.sqlite")
	if len(databasePath) > 0 {
		path = databasePath[0]
	}
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := db.EnsureListenerSchema(ctx, developerPreparationAt); err != nil {
		t.Fatal(err)
	}
	channel, err := db.EnsureChannel(ctx, domain.DefaultChannel())
	if err != nil {
		t.Fatal(err)
	}
	writer, speech := &developerPreparationWriter{}, &developerPreparationSpeech{}
	producer := &editorial.Producer{Store: db, Text: writer, Channel: channel, Memory: editorial.LocalMemory{Reader: db}, Now: func() time.Time { return developerPreparationAt }}
	s := &Server{Store: db, Producer: producer, Audio: &audio.Manager{Dir: t.TempDir(), Speech: speech}, Now: func() time.Time { return developerPreparationAt }}
	producer.JudgeTextProvider = func(context.Context) providers.TextProvider { return writer }
	// Listener-priority fixtures keep their original one-story scope. The
	// readiness loop tests below use the default three-story target explicitly.
	target := 1
	if _, err := db.SaveReadinessRevision(ctx, channel.ID, 0, domain.ReadinessSettings{Preset: domain.ReadinessWhenListening, Customize: &domain.ReadinessCustomize{StoriesKeptReady: &target}}, store.ReadinessRevision{SavedAt: developerPreparationAt, SavedBy: "fixture", Origin: "owner"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SaveProductionPolicyAt(ctx, usage.ProductionPolicy{Weekly: &usage.WeeklyLimits{Timezone: "UTC", DefaultStationMicroUSD: 10_000_000, SharedMicroUSD: 5_000_000, Stations: []usage.WeeklyStationLimit{{StationID: "ai-tech", AdminMicroUSD: 10_000_000}}}}, 1, developerPreparationAt); err != nil {
		t.Fatal(err)
	}
	_, err = db.Import(ctx, []domain.Article{
		{URL: "https://fixture.example/old", Publisher: "Fixture", Title: "Earlier AI research", Excerpt: "An older fixture report.", PublishedAt: developerPreparationAt.Add(-8 * 24 * time.Hour)},
		{URL: "https://fixture.example/model", Publisher: "Fixture", Title: "Atlas AI model weights released", Excerpt: "The fictional model release includes measured results.", PublishedAt: developerPreparationAt.Add(-time.Hour)},
		{URL: "https://fixture.example/robot", Publisher: "Fixture", Title: "Robot navigation research", Excerpt: "A separate fictional experiment compares two methods.", PublishedAt: developerPreparationAt.Add(-2 * time.Hour)},
	}, developerPreparationAt)
	if err != nil {
		t.Fatal(err)
	}
	return s, writer, speech
}

func developerRecordPlayed(t testing.TB, s *Server, channel domain.Channel, at time.Time, ms int64) {
	t.Helper()
	ctx := context.Background()
	stories, err := s.Store.Stories(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var old domain.Story
	for _, story := range stories {
		if story.Title == "Earlier AI research" {
			old = story
		}
	}
	segment := domain.Segment{ID: "played-" + channel.ID, ChannelID: channel.ID, CacheKey: "played-" + channel.ID, StoryID: old.ID, StoryVersion: old.Version, Title: old.Title, Sources: old.Sources, Hosts: channel.Hosts, Turns: []domain.Turn{{HostID: channel.Hosts[0].ID, Text: "A historical local fixture."}}}
	show := domain.Show{ID: "played-" + channel.ID, ChannelID: channel.ID, CreatedAt: at, Hosts: channel.Hosts, Items: []domain.ShowItem{{SegmentID: segment.ID, StoryID: old.ID}}}
	if err = s.Store.Publish(ctx, show, []domain.Segment{segment}); err != nil {
		t.Fatal(err)
	}
	input := store.ListeningHeartbeat{StationID: &channel.ID, Segments: []store.ListeningSegment{{SegmentID: segment.ID}}}
	if _, err := s.Store.RecordListening(ctx, "fixture-listener", channel.ID, input, at.Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	input.ListenedMS, input.Segments[0].ListenedMS, input.Ended = ms, ms, true
	if _, err := s.Store.RecordListening(ctx, "fixture-listener", channel.ID, input, at); err != nil {
		t.Fatal(err)
	}
}

func developerSetPreparation(t testing.TB, s *Server, mode string) {
	t.Helper()
	settings, err := s.Store.DeveloperSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Store.SaveDeveloperSettings(context.Background(), domain.DeveloperSettingsPatch{Revision: settings.Revision, PrepareStories: &mode}, "", true, developerPreparationAt); err != nil {
		t.Fatal(err)
	}
}

func TestDeveloperPreparationDefaultOffAndOnlyTopRecentlyPlayed(t *testing.T) {
	s, writer, speech := developerPreparationFixture(t)
	channel := s.Producer.SnapshotChannel()
	developerRecordPlayed(t, s, channel, developerPreparationAt.Add(-6*24*time.Hour), 500)
	for _, test := range []struct {
		id  string
		age time.Duration
		ms  int64
	}{{"stale", -8 * 24 * time.Hour, 500}, {"opened-only", -time.Hour, 0}} {
		other := channel
		other.ID, other.Name = test.id, test.id
		var err error
		other, err = s.Store.CreateChannel(context.Background(), other)
		if err != nil {
			t.Fatal(err)
		}
		developerRecordPlayed(t, s, other, developerPreparationAt.Add(test.age), test.ms)
	}
	s.prepareDeveloperStories(context.Background())
	if writer.writes.Load() != 0 || speech.calls.Load() != 0 {
		t.Fatal("default preparation generated content")
	}
	developerSetPreparation(t, s, "ahead_of_time")
	pool, err := s.Producer.ListeningPool(context.Background(), "", false, developerPreparationAt)
	if err != nil {
		t.Fatal(err)
	}
	before := editorial.SelectListening(channel, pool, editorial.ListeningOptions{}, developerPreparationAt)
	if before.Selected == nil || before.Selected.ScriptReady {
		t.Fatal("fixture needs a pending top story", before)
	}
	s.prepareDeveloperStories(context.Background())
	s.prepareDeveloperStories(context.Background())
	if writer.writes.Load() != 1 || writer.reviews.Load() != 1 || speech.calls.Load() != 1 || !writer.background.Load() || !speech.background.Load() {
		t.Fatal("top preparation was missing, duplicated or not background", writer.writes.Load(), writer.reviews.Load(), speech.calls.Load())
	}
	for _, id := range []string{"stale", "opened-only"} {
		_, err := s.Store.LastPublishedSegment(context.Background(), before.Selected.StoryID, id)
		if !errors.Is(err, store.ErrNotFound) {
			t.Fatal("idle station received new work", id, err)
		}
	}
	for _, candidate := range append([]editorial.ListeningCandidate{*before.Selected}, before.Upcoming...) {
		segment, err := s.Store.LastPublishedSegment(context.Background(), candidate.StoryID, channel.ID)
		if candidate.CoverageID == before.Selected.CoverageID {
			if err != nil || segment.Review != "model-reviewed" {
				t.Fatal("top story was not checked", segment, err)
			}
		} else if candidate.Title != "Earlier AI research" && !errors.Is(err, store.ErrNotFound) {
			t.Fatal("non-top story was written", candidate, err)
		}
	}
	_, err = s.Store.Import(context.Background(), []domain.Article{{URL: "https://fixture.example/breaking", Title: "Urgent AI infrastructure incident", Publisher: "Fixture", Excerpt: "An invented incident with bounded details.", PublishedAt: developerPreparationAt}}, developerPreparationAt)
	if err != nil {
		t.Fatal(err)
	}
	stories, err := s.Store.Stories(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, story := range stories {
		if story.Title == "Urgent AI infrastructure incident" {
			if _, err := s.Store.SetEditorial(context.Background(), story.ID, 1, true); err != nil {
				t.Fatal(err)
			}
		}
	}
	s.prepareDeveloperStories(context.Background())
	if writer.writes.Load() != 1 || speech.calls.Load() != 1 {
		t.Fatal("a ready story within the 2N margin was repurchased", writer.writes.Load(), speech.calls.Load())
	}
	developerSetPreparation(t, s, "on_play")
	_, err = s.Store.Import(context.Background(), []domain.Article{{URL: "https://fixture.example/later", Title: "New AI policy announcement", Publisher: "Fixture", PublishedAt: developerPreparationAt.Add(time.Second)}}, developerPreparationAt)
	if err != nil {
		t.Fatal(err)
	}
	s.prepareDeveloperStories(context.Background())
	if writer.writes.Load() != 1 || speech.calls.Load() != 1 {
		t.Fatal("disabled preparation generated more content")
	}
}

func TestDeveloperPreparationPendingLeaderBypassesReadyFallbackWithoutRefillingBacklog(t *testing.T) {
	s, writer, speech := developerPreparationFixture(t)
	ctx := context.Background()
	channel := s.Producer.SnapshotChannel()
	developerRecordPlayed(t, s, channel, developerPreparationAt.Add(-time.Minute), 500)
	developerSetPreparation(t, s, "ahead_of_time")
	s.prepareDeveloperStories(ctx)
	if writer.writes.Load() != 1 || speech.calls.Load() != 1 {
		t.Fatal("fixture did not prepare its original leader")
	}
	if _, err := s.Store.Import(ctx, []domain.Article{
		{URL: "https://fixture.example/new-leader", Title: "Urgent AI datacenter incident", Publisher: "Fixture", Excerpt: "An invented incident with a confirmed limited scope.", PublishedAt: developerPreparationAt},
		{URL: "https://fixture.example/second-leader", Title: "Urgent AI policy change", Publisher: "Fixture", Excerpt: "A different fictional breaking development.", PublishedAt: developerPreparationAt},
	}, developerPreparationAt); err != nil {
		t.Fatal(err)
	}
	stories, err := s.Store.Stories(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var leaderID string
	for _, story := range stories {
		if story.Title == "Urgent AI datacenter incident" || story.Title == "Urgent AI policy change" {
			if story.Title == "Urgent AI datacenter incident" {
				leaderID = story.ID
			}
			if _, err := s.Store.SetEditorial(ctx, story.ID, 1, true); err != nil {
				t.Fatal(err)
			}
		}
	}
	settings, err := s.Store.DeveloperSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	depth := 0
	if _, err := s.Store.SaveDeveloperSettings(ctx, domain.DeveloperSettingsPatch{Revision: settings.Revision, PreparationDepth: &depth}, "", true, developerPreparationAt); err != nil {
		t.Fatal(err)
	}
	playback, err := s.resolveListeningSelection(ctx, s.Producer, "", "", false, editorial.ListeningOptions{})
	if err != nil || playback.Selected == nil || !playback.Selected.AudioReady || playback.Selected.StoryID == leaderID || len(playback.ProductionTargets) != 0 {
		t.Fatal("fixture did not retain its ready fallback with browser preparation disabled", playback, err)
	}
	ranked, err := s.resolveListeningSelection(ctx, s.Producer, "", "", false, editorial.ListeningOptions{RankForProduction: true})
	if err != nil || ranked.Selected == nil {
		t.Fatal("missing new ranked leader", err)
	}
	leaderID = ranked.Selected.StoryID
	s.Now = func() time.Time { return developerPreparationAt.Add(domain.IdleRefresh) }
	s.Producer.Now = s.Now
	s.prepareDeveloperStories(ctx)
	if writer.writes.Load() != 2 || writer.reviews.Load() != 2 || speech.calls.Load() != 2 {
		t.Fatal("ready playback fallback hid the higher-ranked pending leader", writer.writes.Load(), writer.reviews.Load(), speech.calls.Load())
	}
	for range 3 {
		s.prepareDeveloperStories(ctx)
	}
	if writer.writes.Load() != 2 || speech.calls.Load() != 2 {
		t.Fatal("completed leader refilled optional production with ordinary backlog", writer.writes.Load(), speech.calls.Load())
	}
	prepared, err := s.Store.LastPublishedSegment(ctx, leaderID, channel.ID)
	if err != nil || prepared.Review != "model-reviewed" {
		t.Fatal("the ranked leader was not published through normal review", prepared, err)
	}
}

func TestDeveloperPreparationYieldsToDifferentListenerTarget(t *testing.T) {
	s, writer, speech := developerPreparationFixture(t)
	developerRecordPlayed(t, s, s.Producer.SnapshotChannel(), developerPreparationAt.Add(-time.Minute), 500)
	developerSetPreparation(t, s, "ahead_of_time")
	writer.started, writer.release = make(chan struct{}), make(chan struct{})
	done := make(chan struct{})
	go func() { s.prepareDeveloperStories(context.Background()); close(done) }()
	select {
	case <-writer.started:
	case <-time.After(time.Second):
		t.Fatal("background writing did not start")
	}
	s.prioritizeListeningPreparation("different-recording-identity")
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("background work held the listener's station")
	}
	drain, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := s.Audio.Wait(drain); err != nil {
		t.Fatal("background shared job did not cancel", err)
	}
	if writer.reviews.Load() != 0 || speech.calls.Load() != 0 {
		t.Fatal("canceled background work dispatched review or speech")
	}
}

func TestDeveloperPreparationDoesNotQueueBehindForegroundWriting(t *testing.T) {
	s, writer, speech := developerPreparationFixture(t)
	ctx := context.Background()
	channel := s.Producer.SnapshotChannel()
	developerRecordPlayed(t, s, channel, developerPreparationAt.Add(-time.Minute), 500)
	developerSetPreparation(t, s, "ahead_of_time")
	pool, err := s.Producer.ListeningPool(ctx, "", false, developerPreparationAt)
	if err != nil {
		t.Fatal(err)
	}
	selection := editorial.SelectListening(channel, pool, editorial.ListeningOptions{}, developerPreparationAt)
	if len(selection.Upcoming) == 0 {
		t.Fatal("fixture needs another listener target")
	}
	writer.started = make(chan struct{})
	release := make(chan struct{})
	writer.release = release
	var once sync.Once
	finish := func() { once.Do(func() { close(release) }) }
	t.Cleanup(finish)
	foregroundDone := make(chan error, 1)
	go func() {
		_, err := s.Producer.PrepareListening(ctx, selection.Upcoming[0].CoverageID, "", false)
		foregroundDone <- err
	}()
	select {
	case <-writer.started:
	case <-time.After(time.Second):
		t.Fatal("foreground writer did not start")
	}
	done := make(chan struct{})
	go func() { s.prepareDeveloperStories(ctx); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("optional preparation queued behind foreground writing")
	}
	finish()
	select {
	case err := <-foregroundDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("foreground writer did not finish")
	}
	if writer.writes.Load() != 1 || speech.calls.Load() != 0 {
		t.Fatal("optional work was queued or generated behind the foreground", writer.writes.Load(), speech.calls.Load())
	}
	if records, err := s.Store.ReadinessPreparations(ctx, channel.ID); err != nil || len(records) != 0 {
		t.Fatal("busy writer created a false readiness start", records, err)
	}
}

func TestDeveloperPreparationAndListenerShareSameTopWork(t *testing.T) {
	synctest.Test(t, developerPreparationAndListenerShareSameTopWork)
}

func developerPreparationAndListenerShareSameTopWork(t *testing.T) {
	s, writer, speech := developerPreparationFixture(t)
	channel := s.Producer.SnapshotChannel()
	developerRecordPlayed(t, s, channel, developerPreparationAt.Add(-time.Minute), 500)
	developerSetPreparation(t, s, "ahead_of_time")
	pool, err := s.Producer.ListeningPool(context.Background(), "", false, developerPreparationAt)
	if err != nil {
		t.Fatal(err)
	}
	selection := editorial.SelectListening(channel, pool, editorial.ListeningOptions{}, developerPreparationAt)
	if selection.Selected == nil {
		t.Fatal("missing top fixture story")
	}
	writer.started = make(chan struct{})
	writer.canceled = make(chan struct{})
	release := make(chan struct{})
	writer.release = release
	var once sync.Once
	finish := func() { once.Do(func() { close(release) }) }
	t.Cleanup(finish)
	backgroundDone := make(chan struct{})
	go func() { s.prepareDeveloperStories(context.Background()); close(backgroundDone) }()
	select {
	case <-writer.started:
	case <-time.After(time.Second):
		t.Fatal("background writing did not start")
	}
	identity := s.stationRecordingIdentity(context.Background(), channel, s.Producer, *selection.Selected)
	s.prioritizeListeningPreparation(identity)
	listenerDone := make(chan error, 1)
	go func() {
		_, joined, err := s.Audio.JoinStationRecording(context.Background(), identity)
		if err == nil && !joined {
			err = errors.New("listener missed the retained exact preparation")
		}
		listenerDone <- err
	}()
	developerSetPreparation(t, s, "on_play")
	s.cancelDeveloperPreparation()
	s.prioritizeListeningPreparation("another-listener-recording-identity")
	synctest.Wait()
	select {
	case <-writer.canceled:
		t.Fatal("optional cancellation revoked the listener's exact shared work")
	default:
	}
	finish()
	select {
	case err := <-listenerDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("listener did not receive shared preparation")
	}
	select {
	case <-backgroundDone:
	case <-time.After(time.Second):
		t.Fatal("background waiter did not finish")
	}
	if writer.writes.Load() != 1 || writer.reviews.Load() != 1 || speech.calls.Load() != 1 || speech.background.Load() {
		t.Fatal("listener duplicated useful background work", writer.writes.Load(), writer.reviews.Load(), speech.calls.Load())
	}
}

func TestDeveloperPreparationDifferentLengthIdentityYieldsInsteadOfPromoting(t *testing.T) {
	s, writer, speech := developerPreparationFixture(t)
	ctx := context.Background()
	channel := s.Producer.SnapshotChannel()
	developerRecordPlayed(t, s, channel, developerPreparationAt.Add(-time.Minute), 500)
	developerSetPreparation(t, s, "ahead_of_time")
	pool, err := s.Producer.ListeningPool(ctx, "", false, developerPreparationAt)
	if err != nil {
		t.Fatal(err)
	}
	selection := editorial.SelectListening(channel, pool, editorial.ListeningOptions{}, developerPreparationAt)
	if selection.Selected == nil {
		t.Fatal("missing top fixture story")
	}
	writer.started = make(chan struct{})
	release := make(chan struct{})
	writer.release = release
	var once sync.Once
	finish := func() { once.Do(func() { close(release) }) }
	t.Cleanup(finish)
	done := make(chan struct{})
	go func() { s.prepareDeveloperStories(ctx); close(done) }()
	select {
	case <-writer.started:
	case <-time.After(time.Second):
		t.Fatal("normal background writer did not start")
	}
	settings, err := s.Store.DeveloperSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	short := "short"
	if _, err := s.Store.SaveDeveloperSettings(ctx, domain.DeveloperSettingsPatch{Revision: settings.Revision, StoryLength: &short}, "", true, developerPreparationAt); err != nil {
		t.Fatal(err)
	}
	pinned, err := s.Producer.PinDeveloperSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s.prioritizeListeningPreparation(s.stationRecordingIdentity(pinned, channel, s.Producer, *selection.Selected))
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("changed length identity promoted obsolete writing")
	}
	drain, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if err := s.Audio.Wait(drain); err != nil {
		t.Fatal("obsolete normal writing did not yield", err)
	}
	if writer.reviews.Load() != 0 || speech.calls.Load() != 0 {
		t.Fatal("obsolete writing advanced after a different listener identity")
	}
	finish()
	result, err := s.prepareStationRecording(pinned, s.Producer, *selection.Selected, "", false, func(context.Context) error { return nil })
	if err != nil || result.RecordingError != nil || result.Segment.Length == nil || result.Segment.Length.WordCeiling != limits.EvidenceFloorWords || writer.writes.Load() != 2 || speech.calls.Load() != 1 {
		t.Fatal("listener reused obsolete normal work instead of its short policy", result.Segment.Length, result.RecordingError, writer.writes.Load(), speech.calls.Load(), err)
	}
}

func TestDeveloperPreparationStopAndBudgetPreventWriting(t *testing.T) {
	for _, stop := range []bool{false, true} {
		t.Run(map[bool]string{true: "stop", false: "budget"}[stop], func(t *testing.T) {
			s, writer, speech := developerPreparationFixture(t)
			developerRecordPlayed(t, s, s.Producer.SnapshotChannel(), developerPreparationAt.Add(-time.Minute), 500)
			developerSetPreparation(t, s, "ahead_of_time")
			budget, payerBudget := usage.MicroUSD(1_000_000), usage.MicroUSD(0)
			if stop {
				payerBudget = budget
			}
			policy := usage.ProductionPolicy{Stopped: stop, Limits: &usage.ProductionLimits{PeriodStart: developerPreparationAt.Add(-time.Hour), PeriodEnd: developerPreparationAt.Add(time.Hour), BudgetMicroUSD: &budget, ConcurrentAttempts: 3, ConcurrentJobs: 3, Payers: []usage.PayerAllowance{{PayerID: "platform", BudgetMicroUSD: &payerBudget, ConcurrentAttempts: 3, ConcurrentJobs: 3}}}}
			policy.Weekly = &usage.WeeklyLimits{Timezone: "UTC", DefaultStationMicroUSD: budget, SharedMicroUSD: budget, Stations: []usage.WeeklyStationLimit{{StationID: "ai-tech", AdminMicroUSD: payerBudget}}}
			current, _ := s.Store.ProductionPolicy(context.Background())
			if _, err := s.Store.SaveProductionPolicy(context.Background(), policy, current.Version); err != nil {
				t.Fatal(err)
			}
			s.Production = &usage.Gate{Repository: s.Store, Now: func() time.Time { return developerPreparationAt }}
			s.Producer.Admission, s.Audio.Admission = s.Production, s.Production
			s.prepareDeveloperStories(context.Background())
			if writer.writes.Load() != 0 || speech.calls.Load() != 0 {
				t.Fatal("blocked background work generated content")
			}
		})
	}
}

func TestDeveloperPreparationWorkerWakesAndDrains(t *testing.T) {
	s, writer, speech := developerPreparationFixture(t)
	developerRecordPlayed(t, s, s.Producer.SnapshotChannel(), developerPreparationAt.Add(-time.Minute), 500)
	writer.started = make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := s.StartNews(ctx, time.Hour)
	developerSetPreparation(t, s, "ahead_of_time")
	s.wakeDeveloperPreparation()
	select {
	case <-writer.started:
	case <-time.After(time.Second):
		t.Fatal("worker did not wake for optional preparation")
	}
	drain, cancelDrain := context.WithTimeout(context.Background(), time.Second)
	defer cancelDrain()
	if err := s.Audio.Wait(drain); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("news worker did not drain optional preparation")
	}
	if writer.writes.Load() != 1 || writer.reviews.Load() != 1 || speech.calls.Load() != 1 || s.NewsStatus().Enabled || s.NewsStatus().Producing {
		t.Fatal("worker failed to prepare one top story or retained active status", writer.writes.Load(), writer.reviews.Load(), speech.calls.Load(), s.NewsStatus())
	}
}

type developerPreparationRoundTrip func(*http.Request) (*http.Response, error)

func (f developerPreparationRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestDeveloperPreparationPacingRetainsWriterReviewAndSpeech(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _, _ := developerPreparationFixture(t)
		ctx := context.Background()
		channel := s.Producer.SnapshotChannel()
		channel.Hosts[0].Voice, channel.Hosts[1].Voice = "Sulafat", "Puck"
		channel, err := s.Store.SaveChannel(ctx, channel, channel.SettingsVersion)
		if err != nil {
			t.Fatal(err)
		}
		s.Producer.SetChannel(channel)
		developerRecordPlayed(t, s, channel, developerPreparationAt.Add(-time.Minute), 500)
		developerSetPreparation(t, s, "ahead_of_time")
		var mu sync.Mutex
		stages := map[string]int{}
		client := &http.Client{Transport: developerPreparationRoundTrip(func(r *http.Request) (*http.Response, error) {
			stage := usage.Scope(r.Context()).Stage
			mu.Lock()
			stages[stage]++
			mu.Unlock()
			var part any
			switch stage {
			case "story_frame":
				part = map[string]string{"text": `{"group":false}`}
			case "editorial_review":
				part = map[string]string{"text": `{"approved":true,"issues":[]}`}
			case "dialogue":
				var payload struct {
					Contents []struct{ Parts []struct{ Text string } }
				}
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || len(payload.Contents) != 1 || len(payload.Contents[0].Parts) != 1 {
					return nil, errors.New("invalid paced fixture request")
				}
				var brief providers.Brief
				if err := json.Unmarshal([]byte(payload.Contents[0].Parts[0].Text), &brief); err != nil {
					return nil, err
				}
				raw, err := (providers.Preview{}).GenerateJSON(r.Context(), providers.JSONRequest{Task: "dialogue", Input: brief})
				if err != nil {
					return nil, err
				}
				part = map[string]string{"text": string(raw)}
			case "speech", "story_audio":
				wav := audio.WAV(providers.Audio{PCM: make([]byte, 4800), SampleRate: 24000, Channels: 1})
				part = map[string]any{"inlineData": map[string]string{"mimeType": "audio/wav", "data": base64.StdEncoding.EncodeToString(wav)}}
			default:
				return nil, errors.New("unexpected paced fixture stage")
			}
			data, err := json.Marshal(map[string]any{"candidates": []any{map[string]any{"finishReason": "STOP", "content": map[string]any{"parts": []any{part}}}}, "usageMetadata": map[string]int{"promptTokenCount": 5, "candidatesTokenCount": 4}})
			if err != nil {
				return nil, err
			}
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(data)), Request: r}, nil
		})}
		rpm := 12.0
		definition := providers.ProviderDefinition{ID: "gemini", Name: "Local fixture", APIType: "gemini", BaseURL: "https://fixture.invalid", Limits: providers.ProviderLimits{RequestsPerMinute: &rpm, MaxAttempts: 1, MaxRetryWaitSeconds: 60}}
		text, speech, err := providers.NewRegistry().Build(providers.Config{TextProvider: "gemini", SpeechProvider: "gemini", TextModel: "gemini-local-paced-text", SpeechModel: "gemini-local-paced-tts", GeminiKey: "local-fixture-only", ProviderDefinitions: map[string]providers.ProviderDefinition{"gemini": definition}}, client)
		if err != nil {
			t.Fatal(err)
		}
		budget := usage.MicroUSD(10_000_000)
		policy := usage.ProductionPolicy{Weekly: &usage.WeeklyLimits{Timezone: "UTC", DefaultStationMicroUSD: 10_000_000, SharedMicroUSD: 5_000_000, Stations: []usage.WeeklyStationLimit{{StationID: "ai-tech", AdminMicroUSD: 10_000_000}}}, Limits: &usage.ProductionLimits{PeriodStart: developerPreparationAt.Add(-time.Hour), PeriodEnd: developerPreparationAt.Add(time.Hour), BudgetMicroUSD: &budget, ConcurrentAttempts: 3, ConcurrentJobs: 3, Payers: []usage.PayerAllowance{{PayerID: "platform", BudgetMicroUSD: &budget, ConcurrentAttempts: 3, ConcurrentJobs: 3}}}}
		current, _ := s.Store.ProductionPolicy(ctx)
		if _, err := s.Store.SaveProductionPolicy(ctx, policy, current.Version); err != nil {
			t.Fatal(err)
		}
		pricing, err := s.Store.PricingSettings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, provider := range []interface{ Info() providers.Info }{text, speech} {
			info := provider.Info()
			pricing.Rates = append(pricing.Rates, usage.Rate{Provider: info.Name, Model: info.Model, Namespace: info.Namespace, InputPerMillion: "1", OutputPerMillion: "3", Source: "fictional fixture"})
		}
		if _, err := s.Store.SavePricing(ctx, pricing, pricing.Version); err != nil {
			t.Fatal(err)
		}
		gate := &usage.Gate{Repository: s.Store, Now: func() time.Time { return developerPreparationAt }}
		for _, provider := range []interface{ Info() providers.Info }{text, speech} {
			if err := providers.ConfigureAdmission(provider, gate); err != nil {
				t.Fatal(err)
			}
		}
		s.Production, s.Producer.Admission, s.Audio.Admission = gate, gate, gate
		s.Producer.Text, s.Audio.Speech = text, speech
		started := time.Now()
		s.prepareDeveloperStories(ctx)
		s.prepareDeveloperStories(ctx)
		mu.Lock()
		defer mu.Unlock()
		if stages["dialogue"] != 1 || stages["editorial_review"] != 1 || stages["speech"]+stages["story_audio"] != 1 || time.Since(started) < 10*time.Second {
			t.Fatal("provider pacing lost approved work or repurchased the writer", stages, time.Since(started))
		}
		events, err := s.Store.UsageEvents(ctx, time.Time{}, channel.ID)
		if err != nil || len(events) != stages["dialogue"]+stages["editorial_review"]+stages["speech"]+stages["story_audio"]+stages["story_frame"] || gate.Running().Jobs != 0 {
			t.Fatal("paced preparation lost attempt accounting or retained admission", events, gate.Running(), err)
		}
	})
}
