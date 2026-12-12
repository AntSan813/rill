package editorial_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
)

type scopedMemoryProbe struct {
	local editorial.LocalMemory
	seen  []providers.MemoryQuery
}

func (m *scopedMemoryProbe) Recall(ctx context.Context, query providers.MemoryQuery) ([]domain.Memory, error) {
	m.seen = append(m.seen, query)
	return m.local.Recall(ctx, query)
}

func acquireScopedReport(t *testing.T, db *store.Store, owner, name string, topic domain.Topic, report domain.Article) domain.Source {
	t.Helper()
	ctx := context.Background()
	connector, err := db.SaveSource(ctx, domain.Source{OwnerID: owner, Name: name, Kind: "rss", URL: "https://example.com/" + name + ".rss", Access: "public", Enabled: true}, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	connection, err := db.SaveConnection(ctx, domain.Connection{SourceID: connector.ID, TopicID: topic.ID, IntervalMinutes: 15, Enabled: true}, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ImportSource(ctx, connector, []domain.Connection{connection}, []domain.Article{report}, 0, now); err != nil {
		t.Fatal(err)
	}
	return connector
}

func TestRelatedMemoryRanksScopedCorpusBeforeLimitForImplicitAndSelectedSources(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		t.Run(fmt.Sprintf("explicit-%t", explicit), func(t *testing.T) {
			ctx := context.Background()
			db, p := setup(t)
			topic, err := db.SaveTopic(ctx, domain.Topic{Name: "Research", Enabled: true}, 0, now)
			if err != nil {
				t.Fatal(err)
			}
			main := source("main", "Atlas language model research deployment choices")
			first := source("related-first", "Atlas benchmark research compares training methods")
			second := source("related-second", "Language model infrastructure changes research experiments")
			connectors := []domain.Source{}
			for i, report := range []domain.Article{main, first, second} {
				connectors = append(connectors, acquireScopedReport(t, db, "", fmt.Sprintf("catalog-%d", i), topic, report))
			}
			mainID := domain.Hash("story", domain.Hash(main.URL))
			if _, err := db.SetEditorial(ctx, mainID, 1, false); err != nil {
				t.Fatal(err)
			}
			channel := p.SnapshotChannel()
			if explicit {
				channel.SourceIDs = []string{}
				for _, connector := range connectors {
					channel.SourceIDs = append(channel.SourceIDs, connector.ID)
				}
			}
			p.SetChannel(channel)
			probe := &scopedMemoryProbe{local: editorial.LocalMemory{Reader: db}}
			p.Memory = probe
			before, err := p.Preview(ctx)
			if err != nil {
				t.Fatal(err)
			}
			queryStory, _ := db.Story(ctx, mainID)
			baseline, err := probe.local.Recall(ctx, providers.MemoryQuery{Story: queryStory, At: now, Limit: 2})
			if err != nil || len(baseline) != 2 {
				t.Fatal("fixture requires two related catalog stories", baseline, err)
			}
			for _, owner := range []string{"alice", "bob"} {
				private := main
				private.Excerpt = "PRIVATE " + owner + " text must never displace permitted context."
				private.Publisher = "PRIVATE " + owner
				acquireScopedReport(t, db, owner, owner, topic, private)
			}
			after, err := p.Preview(ctx)
			if err != nil || domain.JSONHash(before) != domain.JSONHash(after) {
				t.Fatal("private reporting changed another station preview/counts/publishers", before, after, err)
			}
			show, err := prepareTestShow(p, ctx, 1)
			if err != nil || show.Items[0].StoryID != mainID {
				t.Fatal("private stories entered another station production", show, err)
			}
			segment, err := db.Segment(ctx, show.Items[0].SegmentID)
			if err != nil || domain.JSONHash(segment.Memories) != domain.JSONHash(baseline) {
				t.Fatal("global private ranking displaced catalog context", segment.Memories, baseline, err)
			}
			if len(probe.seen) != 1 || probe.seen[0].Corpus == nil || len(probe.seen[0].Corpus) != 3 {
				t.Fatal("memory did not receive the explicit scoped corpus", probe.seen)
			}
			for _, story := range probe.seen[0].Corpus {
				if story.AcquisitionScope != "" {
					t.Fatal("private evidence reached memory provider", story)
				}
			}
		})
	}
}

func TestImplicitSourceDisableRewritesOnlyNewEvidenceAndPreservesHeardCoverageHistory(t *testing.T) {
	ctx := context.Background()
	db, p := setup(t)
	topic, err := db.SaveTopic(ctx, domain.Topic{Name: "Research", Enabled: true}, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	main := source("primary", "Atlas releases an open language model for developers")
	primary := acquireScopedReport(t, db, "", "primary", topic, main)
	other := main
	other.URL, other.Publisher = "https://second.example/corroboration", "Second publisher"
	secondary := acquireScopedReport(t, db, "", "secondary", topic, other)
	channel, err := db.EnsureChannel(ctx, p.SnapshotChannel())
	if err != nil {
		t.Fatal(err)
	}
	p.SetChannel(channel)
	show, err := prepareTestShow(p, ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	old, _ := db.Segment(ctx, show.Items[0].SegmentID)
	if len(old.Sources) != 2 {
		t.Fatal("fixture requires two original citations", old)
	}
	oldCoverage, err := db.StationCoverage(ctx, channel.ID, old.ID)
	if err != nil {
		t.Fatal(err)
	}
	secondary.Enabled = false
	if _, err := db.SaveSource(ctx, secondary, secondary.Version, now); err != nil {
		t.Fatal(err)
	}
	eligible, err := p.EligibleStories(ctx)
	if err != nil || len(eligible) != 1 || len(eligible[0].Sources) != 1 {
		t.Fatal("implicit selection kept disabled evidence", eligible, err)
	}
	pool, err := p.ListeningPool(ctx, "", false, now)
	if err != nil || len(pool) != 1 || pool[0].ScriptReady || pool[0].CoverageID != oldCoverage.CoverageID {
		t.Fatal("disabled source reused a forbidden script or advanced heard key", pool, err)
	}
	next, err := prepareTestShow(p, ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	fresh, _ := db.Segment(ctx, next.Items[0].SegmentID)
	if fresh.ID == old.ID || len(fresh.Sources) != 1 || fresh.Sources[0].ID != domain.Hash(main.URL) {
		t.Fatal("new cached generation contains disabled source", fresh)
	}
	freshCoverage, _ := db.StationCoverage(ctx, channel.ID, fresh.ID)
	if freshCoverage.CoverageID != oldCoverage.CoverageID {
		t.Fatal("source removal manufactured a reporting development", freshCoverage, oldCoverage)
	}
	stillOld, _ := db.Segment(ctx, old.ID)
	stillShow, _ := db.Show(ctx, show.ID)
	if domain.JSONHash(old) != domain.JSONHash(stillOld) || domain.JSONHash(show) != domain.JSONHash(stillShow) {
		t.Fatal("new source scope rewrote historical transcript/show")
	}
	primary.Enabled = false
	if _, err := db.SaveSource(ctx, primary, primary.Version, now); err != nil {
		t.Fatal(err)
	}
	eligible, err = p.EligibleStories(ctx)
	if err != nil || len(eligible) != 0 {
		t.Fatal("all disabled connectors fell back to legacy unrestricted evidence", eligible, err)
	}
}
