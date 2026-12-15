package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

func TestFeedbackCurrentContextNeverCopiesProviderErrorOrPrivateScript(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC)
	db, err := store.Open(filepath.Join(t.TempDir(), "feedback.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	channel := domain.DefaultChannel()
	channel.ID = "context-station"
	if _, err := db.EnsureChannel(ctx, channel); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Import(ctx, []domain.Article{{URL: "https://example.com/fixture", Publisher: "Fixture", Title: "PRIVATE SCRIPT TITLE SENTINEL", Excerpt: "PRIVATE SOURCE BODY SENTINEL", PublishedAt: at}}, at); err != nil {
		t.Fatal(err)
	}
	stories, _ := db.Stories(ctx)
	segment := domain.Segment{ID: "context-segment", CacheKey: "context-segment", StoryID: stories[0].ID, StoryVersion: 1, Title: stories[0].Title, Sources: stories[0].Sources, Turns: []domain.Turn{{Text: "PRIVATE TURN SENTINEL"}}}
	show := domain.Show{ID: "context-show", ChannelID: channel.ID, CreatedAt: at, Items: []domain.ShowItem{{Position: 0, SegmentID: segment.ID}}}
	if err := db.Publish(ctx, show, []domain.Segment{segment}); err != nil {
		t.Fatal(err)
	}
	receipt, err := db.SubmitFeedback(ctx, channel.ID, "local:bob", "bob", false, domain.FeedbackInput{RequestID: "context-report", SegmentID: segment.ID, Category: "audio", Text: "User's own description"}, at)
	if err != nil {
		t.Fatal(err)
	}
	for _, resource := range []string{segment.ID, stories[0].ID} {
		if err := db.RecordUsage(ctx, usage.Event{Operation: usage.Operation{StationID: channel.ID, ResourceID: resource, Provider: "fixture", Model: "fixture-model", Stage: "story_audio"}, At: at, Attempt: 1, Outcome: "failed"}); err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{Store: db, Producer: &editorial.Producer{Store: db, Channel: channel}, Now: func() time.Time { return at.Add(time.Hour) }}
	// Legacy worker diagnostics cannot describe current listener-owned jobs.
	s.news = NewsStatus{ProductionError: "RAW PROVIDER ERROR request_secret=NEVER_COPY_THIS connector=https://private.example", Producing: true, ProductionRetryAt: at.Add(2 * time.Hour)}
	r := httptest.NewRequest("GET", "http://127.0.0.1:8768/v1/admin/feedback/"+receipt.ID, nil)
	r.Header.Set("X-FinalFM-Admin", "true")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != 200 || strings.Contains(w.Body.String(), "SENTINEL") || strings.Contains(w.Body.String(), "NEVER_COPY") || strings.Contains(w.Body.String(), "private.example") || strings.Contains(w.Body.String(), "RAW PROVIDER") {
		t.Fatal("context leaked private script/provider error", w.Code, w.Body.String())
	}
	var response struct {
		Context feedbackCurrentContext `json:"context"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || response.Context.StationUsage.Total.Requests != 2 || response.Context.SegmentUsage.Total.Requests != 1 || response.Context.Production.FailureCode != "" || !response.Context.ObservedAt.Equal(at.Add(time.Hour)) || response.Context.Production.Producing {
		t.Fatal("context was not explicitly current/typed", w.Body.String(), err)
	}
}
