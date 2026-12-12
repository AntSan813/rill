package store_test

import (
	"context"
	"errors"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
	"github.com/AntSan813/rill/internal/store"
	"testing"
)

func TestCatalogMigrationPreservesPublishedEvidenceAndIsOneTime(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	channel, err := db.EnsureChannel(ctx, domain.DefaultChannel())
	if err != nil {
		t.Fatal(err)
	}
	a := article("https://example.com/legacy", "Atlas releases an open language model for developers")
	if _, err = db.Import(ctx, []domain.Article{a}, now); err != nil {
		t.Fatal(err)
	}
	all, _ := db.Stories(ctx)
	original := all[0]
	segment := domain.Segment{ID: "old", StoryID: original.ID, StoryVersion: 1, CacheKey: "old-cache", Sources: original.Sources}
	show := domain.Show{ID: "old-show", ChannelID: channel.ID, CreatedAt: now, Items: []domain.ShowItem{{SegmentID: segment.ID}}}
	if err = db.Publish(ctx, show, []domain.Segment{segment}); err != nil {
		t.Fatal(err)
	}
	if err = db.EnsureCatalog(ctx, []feeds.Feed{{Name: "Example News", URL: "https://example.com/rss"}}, 2, now); err != nil {
		t.Fatal(err)
	}
	migrated, _ := db.Story(ctx, original.ID)
	oldRevision, _ := db.Versions(ctx, original.ID)
	savedSegment, _ := db.Segment(ctx, segment.ID)
	savedShow, _ := db.Show(ctx, show.ID)
	if migrated.Version != original.Version || migrated.Development() != original.Version || len(migrated.TopicIDs) == 0 || domain.JSONHash(oldRevision[0]) != domain.JSONHash(original) || domain.JSONHash(segment) != domain.JSONHash(savedSegment) || domain.JSONHash(show) != domain.JSONHash(savedShow) {
		t.Fatal("migration rewrote published evidence, history or recordings")
	}
	sources, _ := db.Sources(ctx)
	connections, _ := db.Connections(ctx)
	refresh, err := db.ImportSource(ctx, sources[0], connections, []domain.Article{a}, 0, now)
	if err != nil || refresh.Unchanged != 1 || refresh.Updated != 0 {
		t.Fatal("catalog migration invented a report correction")
	}
	sources[0].Name = "Renamed source"
	saved, err := db.SaveSource(ctx, sources[0], 1, now)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.EnsureCatalog(ctx, []feeds.Feed{{Name: "Replace me", URL: "https://replace.example/rss"}}, 9, now); err != nil {
		t.Fatal(err)
	}
	current, _ := db.Sources(ctx)
	if len(current) != 1 || current[0].Name != saved.Name {
		t.Fatal("restart reseeded saved sources")
	}
	if _, err = db.SaveSource(ctx, sources[0], 1, now); !errors.Is(err, store.ErrConflict) {
		t.Fatal("stale source edit accepted")
	}
}

func TestTopicConnectionReclassifiesCachedReportsWithoutChangingDevelopment(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	if err := db.EnsureCatalog(ctx, []feeds.Feed{{Name: "Example News", URL: "https://example.com/rss"}}, 2, now); err != nil {
		t.Fatal(err)
	}
	sources, _ := db.Sources(ctx)
	source := sources[0]
	topics, _ := db.Topics(ctx)
	var tech domain.Topic
	for _, topic := range topics {
		if topic.Name == "Technology" {
			tech = topic
		}
	}
	connection := domain.Connection{SourceID: source.ID, TopicID: tech.ID, Version: 1, IntervalMinutes: 2, Enabled: true}
	a := article("https://example.com/chips", "Atlas introduces inference chips for developers")
	a.Excerpt = "A chip announcement with detailed hardware specifications."
	if _, err := db.ImportSource(ctx, source, []domain.Connection{connection}, []domain.Article{a}, 0, now); err != nil {
		t.Fatal(err)
	}
	stories, _ := db.Stories(ctx)
	initial := stories[0]
	topic, err := db.SaveTopic(ctx, domain.Topic{Name: "Hardware", Keywords: []string{"chip"}, Enabled: true}, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	connection, err = db.SaveConnection(ctx, domain.Connection{SourceID: source.ID, TopicID: topic.ID, IntervalMinutes: 15, Enabled: true}, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	current, _ := db.Story(ctx, initial.ID)
	if current.Development() != initial.Development() || current.Version <= initial.Version || !contains(current.TopicIDs, topic.ID) {
		t.Fatal("cached report classification did not preserve the story's development")
	}
	topic.Keywords = []string{"biology"}
	if _, err = db.SaveTopic(ctx, topic, topic.Version, now); err != nil {
		t.Fatal(err)
	}
	current, _ = db.Story(ctx, initial.ID)
	if contains(current.TopicIDs, topic.ID) {
		t.Fatal("obsolete topic classification survived an edit")
	}
	if _, err = db.SaveConnection(ctx, connection, 0, now); err == nil {
		t.Fatal("stale connection was accepted")
	}
	source.Enabled = false
	if _, err = db.SaveSource(ctx, source, source.Version, now); err != nil {
		t.Fatal(err)
	}
	current, _ = db.Story(ctx, initial.ID)
	if len(current.TopicIDs) != 0 {
		t.Fatal("disabled source kept routing reports")
	}
}
func contains(values []string, target string) bool {
	for _, v := range values {
		if v == target {
			return true
		}
	}
	return false
}

func TestInFlightFetchCannotOverwriteEditedSourceOrConnection(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	if err := db.EnsureCatalog(ctx, []feeds.Feed{{Name: "Example News", URL: "https://example.com/rss"}}, 2, now); err != nil {
		t.Fatal(err)
	}
	sources, _ := db.Sources(ctx)
	source := sources[0]
	connections, _ := db.Connections(ctx)
	run, err := db.BeginFetch(ctx, source, connections, now)
	if err != nil {
		t.Fatal(err)
	}
	source.URL = "https://example.com/replacement.xml"
	updated, err := db.SaveSource(ctx, source, source.Version, now)
	if err != nil {
		t.Fatal(err)
	}
	a := article("https://example.com/stale-result", "Atlas releases an open language model for developers")
	if _, err = db.ImportSource(ctx, source, connections, []domain.Article{a}, run.ID, now); !errors.Is(err, store.ErrConflict) {
		t.Fatal("obsolete source response was imported")
	}
	run.Status = "superseded"
	run.Error = "Source configuration changed"
	if err = db.FinishFetch(ctx, run, connections, now); err != nil {
		t.Fatal(err)
	}
	current, _ := db.Connections(ctx)
	for _, connection := range current {
		if connection.Version <= 1 || !connection.NextDue.IsZero() || !connection.LastSuccess.IsZero() || connection.Error != "" {
			t.Fatal("old attempt overwrote the newly reset schedule")
		}
	}
	counts, _ := db.PipelineCounts(ctx)
	if counts["articles"] != 0 {
		t.Fatal("superseded response leaked reports")
	}
	var tech domain.Connection
	topics, _ := db.Topics(ctx)
	for _, topic := range topics {
		if topic.Name == "Technology" {
			for _, connection := range current {
				if connection.TopicID == topic.ID {
					tech = connection
				}
			}
		}
	}
	run, err = db.BeginFetch(ctx, updated, []domain.Connection{tech}, now)
	if err != nil {
		t.Fatal(err)
	}
	paused := tech
	paused.Enabled = false
	paused, err = db.SaveConnection(ctx, paused, paused.Version, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.ImportSource(ctx, updated, []domain.Connection{tech}, []domain.Article{a}, run.ID, now); err != nil {
		t.Fatal(err)
	}
	all, _ := db.Stories(ctx)
	if len(all) != 0 {
		t.Fatal("disabled connection routed an in-flight report")
	}
	paused.Enabled = true
	if _, err = db.SaveConnection(ctx, paused, paused.Version, now); err != nil {
		t.Fatal(err)
	}
	all, _ = db.Stories(ctx)
	if len(all) != 1 {
		t.Fatal("reconnected topic failed to classify the cached report")
	}
}

func TestPipelineCheckpointLeavesLaterChangesPending(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	if _, err := db.Import(ctx, []domain.Article{article("https://example.com/first", "Atlas releases an open language model for developers")}, now); err != nil {
		t.Fatal(err)
	}
	started, _ := db.PipelineRevision(ctx)
	if _, err := db.Import(ctx, []domain.Article{article("https://example.com/second", "Inference chips reduce data center energy use")}, now); err != nil {
		t.Fatal(err)
	}
	if err := db.AcknowledgePipeline(ctx, "ai-tech", started); err != nil {
		t.Fatal(err)
	}
	needed, err := db.NeedsPipelineEdition(ctx, "ai-tech")
	if err != nil || !needed {
		t.Fatal("production swallowed reporting that arrived after its snapshot")
	}
	latest, _ := db.PipelineRevision(ctx)
	if err := db.AcknowledgePipeline(ctx, "ai-tech", latest); err != nil {
		t.Fatal(err)
	}
	needed, _ = db.NeedsPipelineEdition(ctx, "ai-tech")
	if needed {
		t.Fatal("processed change stayed pending")
	}
}

func TestEvidenceOnlyRevisionAndCorrectionAreSeparateAndImportsRemainAtomic(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	a := article("https://example.com/one", "Atlas releases an open language model for developers")
	if _, err := db.Import(ctx, []domain.Article{a}, now); err != nil {
		t.Fatal(err)
	}
	all, _ := db.Stories(ctx)
	first := all[0]
	b := a
	b.URL = "https://other.example/one"
	b.Publisher = "Independent News"
	b.PublishedAt = now
	result, err := db.Import(ctx, []domain.Article{b}, now)
	if err != nil {
		t.Fatal(err)
	}
	current, _ := db.Story(ctx, first.ID)
	if result.EvidenceOnly != 1 || result.Developments != 0 || current.Development() != first.Development() || current.Version != first.Version+1 || !current.LatestPublishedAt.Equal(first.LatestPublishedAt) {
		t.Fatal("corroboration invented a fresh development")
	}
	b.Excerpt = "Correction: the open model will be released in November, with 42 billion parameters."
	result, err = db.Import(ctx, []domain.Article{b}, now)
	if err != nil {
		t.Fatal(err)
	}
	current, _ = db.Story(ctx, first.ID)
	if result.Developments != 1 || current.Development() != first.Development()+1 {
		t.Fatal("correction did not advance the development")
	}
	versions, _ := db.Versions(ctx, first.ID)
	if domain.JSONHash(versions[len(versions)-1]) != domain.JSONHash(first) {
		t.Fatal("new evidence rewrote the original revision")
	}
	detail, err := db.Report(ctx, domain.Hash("https://other.example/one"))
	if err != nil || len(detail.Versions) != 2 || detail.Versions[1].Report.Excerpt != a.Excerpt {
		t.Fatal("report history was not retained")
	}
	before, _ := db.PipelineCounts(ctx)
	bad := a
	bad.URL = "file:///etc/passwd"
	a.URL = "https://example.com/not-imported"
	if _, err = db.Import(ctx, []domain.Article{a, bad}, now); err == nil {
		t.Fatal("bad batch accepted")
	}
	after, _ := db.PipelineCounts(ctx)
	if domain.JSONHash(before) != domain.JSONHash(after) {
		t.Fatal("failed batch leaked reports or stories")
	}
}
