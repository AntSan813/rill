package api_test

import (
	"context"
	"encoding/json"
	"github.com/AntSan813/rill/internal/acquisition"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
	"github.com/AntSan813/rill/internal/providers"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

type reportConnector struct {
	calls      atomic.Int32
	correction atomic.Bool
	duplicate  bool
}

func (c *reportConnector) Fetch(_ context.Context, source domain.Source, _ time.Time) (feeds.FetchResult, error) {
	c.calls.Add(1)
	path := "first"
	if c.duplicate {
		path = "second"
	}
	excerpt := "Atlas shares model weights with developers."
	if c.correction.Load() {
		excerpt = "Correction: Atlas will share model weights in November, with 42 billion parameters."
	}
	return feeds.FetchResult{Reports: []domain.Article{{URL: "https://example.com/" + path, Publisher: source.Name, Title: "Atlas releases an open language model for developers", Excerpt: excerpt, PublishedAt: now.Add(-time.Hour)}}}, nil
}

func (c *reportConnector) Preview(context.Context, domain.Source, time.Time) ([]feeds.PreviewItem, error) {
	return nil, nil
}

func TestDynamicConnectionSchedulesShareFetchAndReadsNeverRunProviders(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	request(t, h, "POST", "/v1/channels/ai-tech/produce", map[string]int{"count": 1}, 422)
	ctx := context.Background()
	if err := s.Store.EnsureCatalog(ctx, []feeds.Feed{{Name: "Fixture", URL: "https://example.com/rss"}}, 1, now); err != nil {
		t.Fatal(err)
	}
	channel, _ := s.Store.Channel(ctx, "ai-tech")
	s.Producer.SetChannel(channel)
	s.DynamicSources = true
	clock := now
	s.Now = func() time.Time { return clock }
	connector := &reportConnector{}
	s.Connectors = acquisition.Registry{"rss": connector}
	writer := &countingWriter{}
	s.Producer.Text = writer
	connections, _ := s.Store.Connections(ctx)
	var slow domain.Connection
	for _, conn := range connections {
		if slow.TopicID == "" {
			conn.IntervalMinutes = 10
			saved, err := s.Store.SaveConnection(ctx, conn, conn.Version, now)
			if err != nil {
				t.Fatal(err)
			}
			slow = saved
		}
	}
	s.SyncNews(ctx)
	if connector.calls.Load() != 1 || writer.calls.Load() != 0 {
		t.Fatal("shared initial fetch missing or worker wrote a script")
	}
	preparedRequest(t, s, h, "POST", "/v1/channels/ai-tech/produce", map[string]int{"count": 1}, 200)
	first, _ := s.Store.LatestShow(ctx, "ai-tech")
	clock = clock.Add(30 * time.Second)
	s.SyncNews(ctx)
	if connector.calls.Load() != 1 || writer.calls.Load() != 1 {
		t.Fatal("connection fetched before it was due")
	}
	clock = now.Add(time.Minute)
	s.SyncNews(ctx)
	if connector.calls.Load() != 2 || writer.calls.Load() != 1 {
		t.Fatal("due source refetched twice or unchanged reporting rewrote hosts")
	}
	all, _ := s.Store.Connections(ctx)
	for _, conn := range all {
		if conn.TopicID == slow.TopicID && !conn.LastAttempt.Equal(now) {
			t.Fatal("slow connection was consumed by a faster connection")
		}
	}
	clock = now.Add(10 * time.Minute)
	connector.correction.Store(true)
	s.SyncNews(ctx)
	if writer.calls.Load() != 1 {
		t.Fatal("worker wrote a correction without listening")
	}
	preparedRequest(t, s, h, "POST", "/v1/channels/ai-tech/produce", map[string]int{"count": 1}, 200)
	updated, _ := s.Store.LatestShow(ctx, "ai-tech")
	if updated.ID == first.ID || updated.Items[0].Mode != "recap" || writer.calls.Load() != 2 {
		t.Fatal("correction did not publish an update segment")
	}
	events, _ := s.Store.Events(ctx, "", "", 200)
	before := len(events)
	for i := 0; i < 3; i++ {
		request(t, h, http.MethodGet, "/v1/admin/pipeline", nil, 200)
		request(t, h, http.MethodGet, "/v1/topics", nil, 200)
	}
	events, _ = s.Store.Events(ctx, "", "", 200)
	if len(events) != before || writer.calls.Load() != 2 || connector.calls.Load() != 3 {
		t.Fatal("inspection mutated the pipeline or called a provider")
	}
	fetches, _ := s.Store.Fetches(ctx)
	detail := request(t, h, http.MethodGet, fmt.Sprintf("/v1/admin/fetches/%d", fetches[0].ID), nil, 200)
	var captured struct {
		Reports []struct {
			Report domain.Article `json:"report"`
		}
	}
	if err := json.Unmarshal(detail.Body.Bytes(), &captured); err != nil || len(captured.Reports) != 1 {
		t.Fatal("fetch report drilldown is missing")
	}
	request(t, h, http.MethodGet, "/v1/admin/reports/"+captured.Reports[0].Report.ID, nil, 200)
}

func TestCorroboratingSourceDoesNotCreateUpdateEdition(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	request(t, h, "POST", "/v1/channels/ai-tech/produce", map[string]int{"count": 1}, 422)
	ctx := context.Background()
	if err := s.Store.EnsureCatalog(ctx, []feeds.Feed{{Name: "Fixture", URL: "https://example.com/rss"}}, 2, now); err != nil {
		t.Fatal(err)
	}
	s.DynamicSources = true
	channel, _ := s.Store.Channel(ctx, "ai-tech")
	s.Producer.SetChannel(channel)
	writer := &countingWriter{}
	s.Producer.Text = writer
	s.Connectors = acquisition.Registry{"rss": &reportConnector{}}
	s.SyncNews(ctx)
	preparedRequest(t, s, h, "POST", "/v1/channels/ai-tech/produce", map[string]int{"count": 1}, 200)
	first, _ := s.Store.LatestShow(ctx, "ai-tech")
	source, err := s.Store.SaveSource(ctx, domain.Source{Name: "Other", Kind: "rss", URL: "https://other.example/rss", Categories: []string{"Technology"}, Access: "public", Enabled: true}, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	topics, _ := s.Store.Topics(ctx)
	for _, topic := range topics {
		if topic.Name == "Technology" {
			if _, err = s.Store.SaveConnection(ctx, domain.Connection{SourceID: source.ID, TopicID: topic.ID, IntervalMinutes: 2, Enabled: true}, 0, now); err != nil {
				t.Fatal(err)
			}
		}
	}
	// A configuration change legitimately refreshes the rundown once. Then
	// additional matching evidence must not advance its development or call hosts.
	revision, _ := s.Store.PipelineRevision(ctx)
	if err = s.Store.AcknowledgePipeline(ctx, "ai-tech", revision); err != nil {
		t.Fatal(err)
	}
	s.Connectors = acquisition.Registry{"rss": &reportConnector{duplicate: true}}
	s.SyncNews(ctx)
	current, _ := s.Store.LatestShow(ctx, "ai-tech")
	stories, _ := s.Store.Stories(ctx)
	if writer.calls.Load() != 1 || current.ID != first.ID || len(stories) != 1 || len(stories[0].Sources) != 2 || stories[0].Development() != 1 {
		t.Fatal("corroboration regenerated hosts or failed to enrich the story")
	}
}

func TestCatalogEditsAreVersionedAndCustomTopicsReachStation(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	ctx := context.Background()
	if err := s.Store.EnsureCatalog(ctx, s.Feeds, 2, now); err != nil {
		t.Fatal(err)
	}
	s.DynamicSources = true
	channel, _ := s.Store.Channel(ctx, "ai-tech")
	s.Producer.SetChannel(channel)
	s.Producer.Text = unusedMeteredText{}
	w := request(t, h, "POST", "/v1/admin/topics", domain.Topic{Name: "Hardware", Description: "Chips and compute", Keywords: []string{"chip", "gpu"}, Enabled: true}, 200)
	var topic domain.Topic
	if err := json.Unmarshal(w.Body.Bytes(), &topic); err != nil {
		t.Fatal(err)
	}
	request(t, h, "PATCH", "/v1/channels/ai-tech/curation", map[string]any{"settings_version": channel.SettingsVersion, "labels": []string{topic.Name}, "curation": channel.CurationSettings()}, 200)
	saved := s.Producer.SnapshotChannel()
	if len(saved.TopicIDs) != 1 || saved.TopicIDs[0] != topic.ID {
		t.Fatal("station did not connect to the editable topic")
	}
	topic.Name = "Compute"
	request(t, h, "PATCH", "/v1/admin/topics/"+topic.ID, topic, 200)
	renamed := s.Producer.SnapshotChannel()
	if renamed.Labels[0] != "Compute" || renamed.TopicIDs[0] != topic.ID || renamed.SettingsVersion <= saved.SettingsVersion {
		t.Fatal("topic rename did not preserve the station relationship")
	}
	request(t, h, "PATCH", "/v1/admin/topics/"+topic.ID, topic, 409)
	topic.Name = ""
	topic.Version++
	request(t, h, "PATCH", "/v1/admin/topics/"+topic.ID, topic, 400)
	request(t, h, "POST", "/v1/admin/sources", domain.Source{Name: "Future scraper", Kind: "scrape", URL: "https://example.com", Access: "public", Enabled: true}, 400)
}

func TestAdminCurrentEditionCanBeAnOlderCachedManifest(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	first := importedShow(t, s, h)
	ctx := context.Background()
	for i := 1; i <= 13; i++ {
		later := first
		later.ID = fmt.Sprintf("edition-%d", i)
		later.CreatedAt = first.CreatedAt.Add(time.Duration(i) * time.Minute)
		if err := s.Store.Publish(ctx, later, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Store.ActivateShow(ctx, first); err != nil {
		t.Fatal(err)
	}
	w := request(t, h, http.MethodGet, "/v1/admin/pipeline", nil, 200)
	var body struct {
		Current  domain.Show   `json:"current_edition"`
		Editions []domain.Show `json:"editions"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Current.ID != first.ID || len(body.Editions) != 12 {
		t.Fatal("admin hid the active cached edition outside its recent-history window")
	}
	request(t, h, http.MethodGet, "/v1/shows/"+first.ID, nil, 200)
}
