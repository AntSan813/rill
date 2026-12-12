package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
)

func originalStation(t *testing.T, f secureFixture, visibility string) domain.Channel {
	t.Helper()
	w := secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/channels", map[string]any{"name": "Original creator station", "visibility": visibility, "publication_mode": "manual", "source_mode": "original_only", "source_ids": []string{}, "topic_ids": []string{}}, 201, nil)
	var value domain.Channel
	if err := json.Unmarshal(w.Body.Bytes(), &value); err != nil {
		t.Fatal(err)
	}
	if value.PublicationMode != "manual" || value.SourceMode != "original_only" || value.SourceIDs == nil || len(value.SourceIDs) != 0 || len(value.TopicIDs) != 0 {
		t.Fatal("original-only creation lost explicit empty selection", value)
	}
	return value
}

func originalScript(title string) domain.CreatorContent {
	return domain.CreatorContent{Title: title, Context: "The author's context is separate from sourced reporting.", References: []domain.Reference{}, Turns: []domain.Turn{
		{HostID: "mara", Kind: "commentary", Text: "Here is the creator's own explanation of these choices.", SourceIDs: []string{}},
		{HostID: "jules", Kind: "question", Text: "What should this station's audience think about next?", SourceIDs: []string{}},
	}}
}

func creatorDraftRequest(t *testing.T, f secureFixture, station domain.Channel, content domain.CreatorContent) domain.CreatorDraft {
	t.Helper()
	w := secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/channels/"+station.ID+"/drafts", map[string]any{"content": content}, 201, nil)
	var value domain.CreatorDraft
	if err := json.Unmarshal(w.Body.Bytes(), &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func creatorPublishRequest(t *testing.T, f secureFixture, station domain.Channel, draft domain.CreatorDraft, requestID, kind, audience string) store.CreatorPublishResult {
	t.Helper()
	request := store.CreatorPublishRequest{Revision: draft.Revision, SettingsVersion: station.SettingsVersion, RequestID: requestID, ChangeKind: kind, Audience: audience}
	w := secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/channels/"+station.ID+"/drafts/"+draft.ID+"/publish", request, 200, nil)
	var result store.CreatorPublishResult
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestCreatorInvitedDraftsPublicationAndExactOldAudio(t *testing.T) {
	f := invitedFixture(t)
	f.server.Producer.Text = unusedMeteredText{}
	speech := &segueSpeech{}
	f.server.Audio.Speech = speech
	station := originalStation(t, f, "community")
	path := "/v1/channels/" + station.ID
	secureRequest(t, f.handler, f.aliceCookie, "POST", path+"/produce", map[string]any{}, 422, nil)
	secureRequest(t, f.handler, f.bobCookie, "GET", path+"/drafts", nil, 403, nil)
	draft := creatorDraftRequest(t, f, station, originalScript("The creator's original technology perspective"))
	secureRequest(t, f.handler, f.bobCookie, "GET", path+"/drafts/"+draft.ID, nil, 403, map[string]string{"X-FinalFM-Listener": f.alice.ListenerID})
	content := draft.Content
	content.Context = "EXACT OWNER CONTEXT, not the first reference's excerpt."
	w := secureRequest(t, f.handler, f.aliceCookie, "PATCH", path+"/drafts/"+draft.ID, map[string]any{"revision": draft.Revision, "content": content}, 200, nil)
	if err := json.Unmarshal(w.Body.Bytes(), &draft); err != nil {
		t.Fatal(err)
	}
	conflict := secureRequest(t, f.handler, f.aliceCookie, "PATCH", path+"/drafts/"+draft.ID, map[string]any{"revision": 1, "content": originalScript("stale")}, 409, nil)
	if !strings.Contains(conflict.Body.String(), "draft_changed") {
		t.Fatal("save conflict has no recoverable code")
	}
	secureRequest(t, f.handler, f.aliceCookie, "POST", path+"/drafts/"+draft.ID+"/publish", store.CreatorPublishRequest{Revision: draft.Revision, SettingsVersion: 999, RequestID: "stale-cast", ChangeKind: "style"}, 409, nil)
	first := creatorPublishRequest(t, f, station, draft, "first-operation", "style", "")
	if speech.calls.Load() != 0 {
		t.Fatal("creation/save/publication requested voice")
	}
	if first.Publication.AuthorHandle != f.alice.Handle || first.Segment.AuthorHandle != f.alice.Handle || first.Publication.Audience != "community" || first.Publication.Review != "creator-authored-unreviewed" {
		t.Fatal("published authorship/audience/review is wrong", first)
	}
	if _, err := f.server.Store.LatestShow(context.Background(), station.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("publication replaced active playout", err)
	}
	story := secureRequest(t, f.handler, f.bobCookie, "GET", "/v1/stories/"+first.Segment.StoryID, nil, 200, nil)
	if !strings.Contains(story.Body.String(), content.Context) || strings.Contains(story.Body.String(), f.alice.AccountID) {
		t.Fatal("story page lost exact creator context or exposed account", story.Body.String())
	}
	secureRequest(t, f.handler, f.bobCookie, "GET", "/v1/stories?channel_id="+station.ID, nil, 200, nil)
	audioPath := "/v1/segments/" + first.Segment.ID + "/audio"
	secureRequest(t, f.handler, f.bobCookie, "POST", audioPath, map[string]any{}, 200, nil)
	oldAudio := secureRequest(t, f.handler, f.bobCookie, "GET", audioPath, nil, 200, nil)
	oldKey := oldAudio.Header().Get("ETag")
	content.Turns = append([]domain.Turn{}, content.Turns...)
	content.Turns[0].Text = "A revised wording preserves this same authored treatment."
	w = secureRequest(t, f.handler, f.aliceCookie, "PATCH", path+"/drafts/"+draft.ID, map[string]any{"revision": draft.Revision, "content": content}, 200, nil)
	if err := json.Unmarshal(w.Body.Bytes(), &draft); err != nil {
		t.Fatal(err)
	}
	second := creatorPublishRequest(t, f, station, draft, "second-operation", "style", "")
	if second.Publication.Coverage() != first.Publication.Coverage() || second.Segment.ID == first.Segment.ID {
		t.Fatal("style edit confused coverage and media")
	}
	if got := secureRequest(t, f.handler, f.bobCookie, "GET", audioPath, nil, 200, nil); got.Header().Get("ETag") != oldKey {
		t.Fatal("old transcript/audio identity changed")
	}
	secureRequest(t, f.handler, f.bobCookie, "GET", "/v1/segments/"+second.Segment.ID+"/audio", nil, 409, nil)
	secureRequest(t, f.handler, f.bobCookie, "GET", path+"/publications/"+first.Publication.ID, nil, 200, nil)
	retry := secureRequest(t, f.handler, f.aliceCookie, "POST", path+"/drafts/"+draft.ID+"/publish", store.CreatorPublishRequest{Revision: 2, SettingsVersion: station.SettingsVersion, RequestID: "first-operation", ChangeKind: "style"}, 200, nil)
	var result store.CreatorPublishResult
	if err := json.Unmarshal(retry.Body.Bytes(), &result); err != nil || result.Publication.ID != first.Publication.ID || result.Publication.SupersededAt.IsZero() {
		t.Fatal("old completed retry failed after later publish", result, err)
	}
	persisted, _ := f.server.Store.Channel(context.Background(), station.ID)
	if persisted.SourceIDs == nil || len(persisted.SourceIDs) != 0 || persisted.TopicIDs == nil || len(persisted.TopicIDs) != 0 {
		t.Fatal("empty source selection did not persist")
	}
	secureRequest(t, f.handler, f.aliceCookie, "PATCH", path+"/curation", map[string]any{"settings_version": 1, "labels": []string{}, "topic_ids": []string{}, "source_ids": []string{}, "curation": persisted.CurationSettings()}, 200, nil)
}

func TestCreatorPublishedCopyDoesNotReadMutableEvidenceOrAnotherOwner(t *testing.T) {
	f := invitedFixture(t)
	f.server.Producer.Text = unusedMeteredText{}
	stationBody := map[string]any{"name": "Edited research", "visibility": "community", "source_mode": "catalog", "source_ids": f.station.SourceIDs, "topic_ids": f.station.TopicIDs}
	w := secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/channels", stationBody, 201, nil)
	var station domain.Channel
	if err := json.Unmarshal(w.Body.Bytes(), &station); err != nil {
		t.Fatal(err)
	}
	if station.PublicationMode != "manual" {
		t.Fatal("new invited station automatically publishes")
	}
	path := "/v1/channels/" + station.ID
	w = secureRequest(t, f.handler, f.aliceCookie, "POST", path+"/drafts", map[string]string{"from_segment_id": f.segment.ID}, 201, nil)
	var draft domain.CreatorDraft
	if err := json.Unmarshal(w.Body.Bytes(), &draft); err != nil {
		t.Fatal(err)
	}
	if draft.Origin != "reported" || draft.SourceReview != f.segment.Review || draft.StorySnapshot.Development() != f.segment.Development() || !strings.Contains(w.Body.String(), "Immutable published evidence") || strings.Contains(w.Body.String(), "UNPUBLISHED-GLOBAL-BODY") {
		t.Fatal("copy read mutable global evidence or lost source provenance", w.Body.String())
	}
	secureRequest(t, f.handler, f.aliceCookie, "POST", path+"/drafts/"+draft.ID+"/publish", store.CreatorPublishRequest{Revision: 1, SettingsVersion: 1, RequestID: "old-development", ChangeKind: "style"}, 409, nil)
	// Publish the fixture's exact newer reporting snapshot, then edit that
	// transcript. This is fixture text, not a claim of reviewed provider speech.
	latest, err := f.server.Store.Story(context.Background(), f.segment.StoryID)
	if err != nil {
		t.Fatal(err)
	}
	newer := f.segment
	newer.ID, newer.CacheKey = domain.Hash("copied-newer-fixture", f.segment.ID), domain.Hash("copied-newer-cache", f.segment.ID)
	newer.StoryVersion, newer.DevelopmentVersion, newer.Sources = latest.Version, latest.Development(), latest.Sources
	fixtureShow := domain.Show{ID: "newer-reporting-copy-fixture", ChannelID: f.station.ID, CreatedAt: now.Add(time.Minute), Hosts: f.station.Hosts, Items: []domain.ShowItem{{Position: 0, SegmentID: newer.ID, StoryID: newer.StoryID, Title: newer.Title}}}
	if err := f.server.Store.Publish(context.Background(), fixtureShow, []domain.Segment{newer}); err != nil {
		t.Fatal(err)
	}
	w = secureRequest(t, f.handler, f.aliceCookie, "POST", path+"/drafts", map[string]string{"from_segment_id": newer.ID}, 201, nil)
	if err := json.Unmarshal(w.Body.Bytes(), &draft); err != nil {
		t.Fatal(err)
	}
	draft.Content.Context = "The creator's own context for the exact published evidence."
	draft.Content.Turns[0].Text = "The creator chose to explain these published measurements differently."
	w = secureRequest(t, f.handler, f.aliceCookie, "PATCH", path+"/drafts/"+draft.ID, map[string]any{"revision": draft.Revision, "content": draft.Content}, 200, nil)
	if err := json.Unmarshal(w.Body.Bytes(), &draft); err != nil {
		t.Fatal(err)
	}
	edited := creatorPublishRequest(t, f, station, draft, "published-edit", "style", "community")
	if edited.Publication.Origin != domain.OriginReported || edited.Publication.Development != newer.Development() || edited.Segment.Review != "creator-edited-unreviewed" || edited.Publication.SourceReview != newer.Review || edited.Segment.SourceReview != newer.Review || domain.JSONHash(edited.Segment.Sources) != domain.JSONHash(newer.Sources) {
		t.Fatal("published edit lost pinned evidence/review", edited)
	}
	w = secureRequest(t, f.handler, f.aliceCookie, "GET", "/v1/segments/"+edited.Segment.ID, nil, 200, nil)
	var standalone domain.Segment
	if err := json.Unmarshal(w.Body.Bytes(), &standalone); err != nil || standalone.SourceReview != newer.Review || standalone.Review != "creator-edited-unreviewed" {
		t.Fatal("standalone segment lost immutable source review", w.Body.String(), err)
	}
	w = secureRequest(t, f.handler, f.aliceCookie, "POST", path+"/drafts", map[string]string{"from_segment_id": edited.Segment.ID}, 201, nil)
	var copiedAgain domain.CreatorDraft
	if err := json.Unmarshal(w.Body.Bytes(), &copiedAgain); err != nil || copiedAgain.SourceReview != newer.Review {
		t.Fatal("a second edit discarded original source review", w.Body.String(), err)
	}
	original, _ := f.server.Store.Segment(context.Background(), newer.ID)
	if original.Turns[0].Text == edited.Segment.Turns[0].Text {
		t.Fatal("editing rewrote the starting transcript")
	}
	w = secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/channels", stationBody, 201, nil)
	var other domain.Channel
	if err := json.Unmarshal(w.Body.Bytes(), &other); err != nil {
		t.Fatal(err)
	}
	secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/channels/"+other.ID+"/drafts", map[string]string{"from_segment_id": f.segment.ID}, 404, map[string]string{"X-FinalFM-Listener": f.alice.ListenerID})
}

func TestCreatorWithdrawalAndPrivateAudienceFenceEveryManifestAndCachedMedia(t *testing.T) {
	f := invitedFixture(t)
	f.server.Producer.Text = &segueWriter{}
	speech := &segueSpeech{}
	f.server.Audio.Speech = speech
	station := originalStation(t, f, "community")
	path := "/v1/channels/" + station.ID
	first := creatorPublishRequest(t, f, station, creatorDraftRequest(t, f, station, originalScript("Model benchmarks compare inference choices")), "publish-a", "style", "community")
	second := creatorPublishRequest(t, f, station, creatorDraftRequest(t, f, station, originalScript("University research considers evaluation methods")), "publish-b", "style", "community")
	manifest := domain.Show{ID: "creator-historical-manifest", ChannelID: station.ID, Hosts: station.Hosts, CreatedAt: now, Writer: "creator", Items: []domain.ShowItem{
		{Position: 0, SegmentID: first.Segment.ID, StoryID: first.Segment.StoryID, Title: first.Segment.Title, Mode: "authored", BridgeAfter: []domain.Turn{{HostID: "mara", Text: "A preserved historical handoff for the fixture.", Kind: "commentary"}}},
		{Position: 1, SegmentID: second.Segment.ID, StoryID: second.Segment.StoryID, Title: second.Segment.Title, Mode: "authored"},
	}}
	if err := f.server.Store.Publish(context.Background(), manifest, nil); err != nil {
		t.Fatal(err)
	}
	segmentPath := "/v1/segments/" + first.Segment.ID + "/audio"
	showPath := "/v1/shows/" + manifest.ID
	bridgePath := showPath + "/bridges/0/audio"
	seguePath := fmt.Sprintf("%s/transitions/%s/%s/0/audio", path, first.Segment.ID, second.Segment.ID)
	for _, route := range []string{segmentPath, showPath + "/audio", bridgePath, seguePath} {
		secureRequest(t, f.handler, f.bobCookie, "POST", route, map[string]any{}, 200, nil)
	}
	before := speech.calls.Load()
	w := secureRequest(t, f.handler, f.aliceCookie, "POST", path+"/publications/"+first.Publication.ID+"/withdraw", map[string]any{}, 200, nil)
	if !strings.Contains(w.Body.String(), "withdrawn_at") {
		t.Fatal("withdrawal did not persist")
	}
	for _, route := range []string{showPath, path + "/show", "/v1/segments/" + first.Segment.ID, path + "/publications/" + first.Publication.ID, "/v1/stories/" + first.Segment.StoryID} {
		secureRequest(t, f.handler, f.bobCookie, "GET", route, nil, 404, nil)
	}
	for _, route := range []string{segmentPath, showPath + "/audio", bridgePath, seguePath} {
		for _, method := range []string{"GET", "HEAD"} {
			secureRequest(t, f.handler, f.bobCookie, method, route, nil, 404, map[string]string{"If-None-Match": "cached", "Range": "bytes=0-43"})
		}
		secureRequest(t, f.handler, f.bobCookie, "POST", route, map[string]any{}, 404, nil)
	}
	if speech.calls.Load() != before {
		t.Fatal("withdrawn media request generated provider speech")
	}
	secureRequest(t, f.handler, f.aliceCookie, "GET", showPath, nil, 200, nil)
	secureRequest(t, f.handler, f.aliceCookie, "GET", segmentPath, nil, 200, nil)
	library := secureRequest(t, f.handler, f.bobCookie, "GET", "/v1/stories?channel_id="+station.ID, nil, 200, nil)
	if strings.Contains(library.Body.String(), first.Segment.Title) || !strings.Contains(library.Body.String(), second.Segment.Title) {
		t.Fatal("withdrawn story leaked into library or revoked unrelated publication", library.Body.String())
	}
	private := creatorPublishRequest(t, f, station, creatorDraftRequest(t, f, station, originalScript("Private owner commentary")), "publish-private", "style", "private")
	privateShow := domain.Show{ID: "mixed-private-manifest", ChannelID: station.ID, Hosts: station.Hosts, CreatedAt: now.Add(time.Minute), Items: []domain.ShowItem{{Position: 0, SegmentID: second.Segment.ID}, {Position: 1, SegmentID: private.Segment.ID}}}
	if err := f.server.Store.Publish(context.Background(), privateShow, nil); err != nil {
		t.Fatal(err)
	}
	secureRequest(t, f.handler, f.bobCookie, "GET", "/v1/shows/"+privateShow.ID, nil, 404, nil)
	secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/shows/"+privateShow.ID+"/audio", map[string]any{}, 404, nil)
	produced := secureRequest(t, f.handler, f.bobCookie, "POST", path+"/produce", map[string]any{}, 200, nil)
	if strings.Contains(produced.Body.String(), "Private owner commentary") || strings.Contains(produced.Body.String(), first.Segment.ID) || !strings.Contains(produced.Body.String(), second.Segment.ID) {
		t.Fatal("manual assembly admitted private/withdrawn publication", produced.Body.String())
	}
}

func TestCreatorWithdrawalDuringSharedRenderRechecksPublication(t *testing.T) {
	f := invitedFixture(t)
	station := originalStation(t, f, "community")
	pub := creatorPublishRequest(t, f, station, creatorDraftRequest(t, f, station, originalScript("A publication withdrawn during audio preparation")), "long-render", "style", "community")
	speech := &withdrawalSpeech{started: make(chan struct{}, 1), release: make(chan struct{})}
	f.server.Audio.Speech = speech
	requestPath := "/v1/shows/" + domain.Hash("creator-publication-show-v1", pub.Publication.ID) + "/audio"
	done := make(chan int, 1)
	go func() {
		w := secureRequest(t, f.handler, f.bobCookie, "POST", requestPath, map[string]any{}, 404, nil)
		done <- w.Code
	}()
	select {
	case <-speech.started:
	case <-time.After(2 * time.Second):
		t.Fatal("fixture render did not start")
	}
	secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/channels/"+station.ID+"/publications/"+pub.Publication.ID+"/withdraw", map[string]any{}, 200, nil)
	close(speech.release)
	select {
	case code := <-done:
		if code != 404 {
			t.Fatal("late shared render leaked withdrawn media", code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("fixture render did not finish")
	}
	if speech.calls.Load() == 0 {
		t.Fatal("fixture did not exercise in-flight rendering")
	}
}

type withdrawalSpeech struct {
	calls   atomic.Int32
	started chan struct{}
	release chan struct{}
}

func (p *withdrawalSpeech) Info() providers.Info {
	return providers.Info{Name: "withdrawal-fixture", Mode: "generated"}
}
func (p *withdrawalSpeech) Synthesize(ctx context.Context, _ providers.SpeechRequest) (providers.Audio, error) {
	if p.calls.Add(1) == 1 {
		p.started <- struct{}{}
	}
	select {
	case <-p.release:
		return providers.Audio{PCM: make([]byte, 4800), SampleRate: 24000, Channels: 1}, nil
	case <-ctx.Done():
		return providers.Audio{}, ctx.Err()
	}
}
