package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/plans"
)

type flowResponse struct {
	From               time.Time `json:"from"`
	To                 time.Time `json:"to"`
	SourcesChecked     int       `json:"sources_checked"`
	SourcesTotal       int       `json:"sources_total"`
	Reports            int       `json:"reports"`
	StoriesUpdated     int       `json:"stories_updated"`
	SegmentsMade       int       `json:"segments_made"`
	SegmentsUnfinished int       `json:"segments_unfinished"`
	SegmentsInProgress int       `json:"segments_in_progress"`
	UnfinishedSegments []struct {
		StoryID   string    `json:"story_id"`
		Title     string    `json:"title"`
		StartedAt time.Time `json:"started_at"`
	} `json:"unfinished_segments"`
}

func TestPipelineFlowCountsTheLastDayForAdministratorsOnly(t *testing.T) {
	f := invitedFixture(t)
	ctx := context.Background()
	operator := auth.Account{Principal: auth.Principal{AccountID: "flow-admin", ListenerID: "flow-admin-listener", Handle: "flow-admin", Role: "admin"}, Active: true, BaseTier: plans.Free, CreatedAt: now}
	if err := f.server.Store.CreateAccount(ctx, operator); err != nil {
		t.Fatal(err)
	}
	admin := loginCookie(t, f.server, f.handler, operator)
	read := func() flowResponse {
		t.Helper()
		var value flowResponse
		w := secureRequest(t, f.handler, admin, http.MethodGet, "/v1/admin/pipeline/flow", nil, 200, nil)
		if err := json.Unmarshal(w.Body.Bytes(), &value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	base := read()
	if !base.To.Equal(now) || !base.From.Equal(now.Add(-24*time.Hour)) {
		t.Fatalf("period %s–%s", base.From, base.To)
	}
	// The fixture imported one catalog report at now and produced its conversation.
	if base.SourcesChecked != 0 || base.SourcesTotal < 1 || base.Reports != 1 || base.StoriesUpdated != 1 || base.SegmentsMade != 1 || base.SegmentsUnfinished != 0 || len(base.UnfinishedSegments) != 0 {
		t.Fatalf("base flow %+v", base)
	}

	// Another listener's own feed, reporting and conversation attempts stay out.
	owned := ownedSource(t, f, f.aliceCookie, "Alpha private connector", "https://alpha.example/private-feed.xml")
	connection := sourceResearchConnection(t, f, f.aliceCookie, owned)
	if _, err := f.server.Store.BeginFetch(ctx, owned, []domain.Connection{connection}, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	importStationReports(t, f.server, owned, []domain.Article{{URL: "https://news.example/owned-flow", Publisher: owned.Name, Title: "University Aurora AI research publishes private measurements", Excerpt: "Owned acquisition.", PublishedAt: now.Add(-time.Hour)}})
	stories, err := f.server.Store.Stories(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, story := range stories {
		if story.AcquisitionScope == f.alice.ListenerID {
			if err := f.server.Store.RecordPipelineEvent(ctx, domain.PipelineEvent{At: now.Add(-time.Hour), Kind: "segment_writing", StoryID: story.ID}); err != nil {
				t.Fatal(err)
			}
		}
	}
	afterForeign := read()
	afterForeign.SourcesTotal = base.SourcesTotal
	if afterForeign.SourcesChecked != base.SourcesChecked || afterForeign.Reports != base.Reports || afterForeign.StoriesUpdated != base.StoriesUpdated || afterForeign.SegmentsUnfinished != 0 {
		t.Fatalf("another owner's activity was counted: %+v", afterForeign)
	}

	// Catalog activity inside the period counts; activity before it does not.
	sources, err := f.server.Store.Sources(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var catalog []domain.Source
	for _, source := range sources {
		if source.OwnerID == "" && source.Enabled {
			catalog = append(catalog, source)
		}
	}
	if _, err := f.server.Store.BeginFetch(ctx, catalog[0], nil, now.Add(-24*time.Hour-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.server.Store.BeginFetch(ctx, catalog[1], nil, now.Add(-24*time.Hour+time.Minute)); err != nil {
		t.Fatal(err)
	}
	importStationReports(t, f.server, catalog[0], []domain.Article{{URL: "https://example.com/flow-new", Publisher: catalog[0].Name, Title: "A university AI research lab reports new benchmark measurements", Excerpt: "A second fictional report.", PublishedAt: now.Add(-time.Minute)}})
	stories, err = f.server.Store.Stories(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var fresh domain.Story
	for _, story := range stories {
		if story.Title == "A university AI research lab reports new benchmark measurements" {
			fresh = story
		}
	}
	if fresh.ID == "" {
		t.Fatal("fixture story missing")
	}
	for _, event := range []domain.PipelineEvent{
		{At: now.Add(-11 * time.Minute), Kind: "segment_writing", StoryID: fresh.ID},
		{At: now.Add(-time.Minute), Kind: "segment_writing", StoryID: fresh.ID},
		{At: now.Add(-time.Minute), Kind: "segment_writing", StoryID: f.segment.StoryID}, // its conversation was saved at now
		{At: now.Add(-25 * time.Hour), Kind: "segment_writing", StoryID: fresh.ID},
	} {
		if err := f.server.Store.RecordPipelineEvent(ctx, event); err != nil {
			t.Fatal(err)
		}
	}
	events, err := f.server.Store.Events(ctx, "", "", 200)
	if err != nil {
		t.Fatal(err)
	}
	fetches, err := f.server.Store.Fetches(ctx)
	if err != nil {
		t.Fatal(err)
	}
	attempts, err := f.server.Store.UsageEvents(ctx, now.Add(-48*time.Hour), "")
	if err != nil {
		t.Fatal(err)
	}
	got := read()
	if got.SourcesChecked != 1 || got.Reports != base.Reports+1 || got.StoriesUpdated != base.StoriesUpdated+1 || got.SegmentsMade != base.SegmentsMade || got.SegmentsUnfinished != 1 || got.SegmentsInProgress != 1 {
		t.Fatalf("flow %+v (base %+v)", got, base)
	}
	if len(got.UnfinishedSegments) != 1 || got.UnfinishedSegments[0].StoryID != fresh.ID || got.UnfinishedSegments[0].Title != fresh.Title || !got.UnfinishedSegments[0].StartedAt.Equal(now.Add(-11*time.Minute)) {
		t.Fatalf("unfinished attempts %+v", got.UnfinishedSegments)
	}

	// Reads write nothing and make no provider attempt.
	eventsAfter, _ := f.server.Store.Events(ctx, "", "", 200)
	fetchesAfter, _ := f.server.Store.Fetches(ctx)
	attemptsAfter, err := f.server.Store.UsageEvents(ctx, now.Add(-48*time.Hour), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(eventsAfter) != len(events) || len(fetchesAfter) != len(fetches) || len(attemptsAfter) != len(attempts) {
		t.Fatalf("a flow read wrote records: events %d→%d, fetches %d→%d, provider attempts %d→%d", len(events), len(eventsAfter), len(fetches), len(fetchesAfter), len(attempts), len(attemptsAfter))
	}

	// An ordinary listener and a signed-out browser are refused.
	secureRequest(t, f.handler, f.bobCookie, http.MethodGet, "/v1/admin/pipeline/flow", nil, 403, nil)
	secureRequest(t, f.handler, nil, http.MethodGet, "/v1/admin/pipeline/flow", nil, 401, nil)
}
