package store_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
)

func scopedSourceFixture(t *testing.T, db *store.Store, owner, name string, topic domain.Topic) (domain.Source, domain.Connection) {
	t.Helper()
	source, err := db.SaveSource(context.Background(), domain.Source{OwnerID: owner, Name: name, Kind: "rss", URL: "https://example.com/owned-rss", Access: "public", Enabled: true}, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	connection, err := db.SaveConnection(context.Background(), domain.Connection{SourceID: source.ID, TopicID: topic.ID, Enabled: true, IntervalMinutes: 15}, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	return source, connection
}

func TestOwnedReportsSameURLIsolateIdentityGroupingDevelopmentAndPublishedHistory(t *testing.T) {
	for _, privateFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("private-first-%t", privateFirst), func(t *testing.T) {
			ctx, db := context.Background(), database(t)
			topic, err := db.SaveTopic(ctx, domain.Topic{Name: "Everything", Enabled: true}, 0, now)
			if err != nil {
				t.Fatal(err)
			}
			catalog, catalogConnection := scopedSourceFixture(t, db, "", "Same source name", topic)
			alice, aliceConnection := scopedSourceFixture(t, db, "alice", "Same source name", topic)
			bob, bobConnection := scopedSourceFixture(t, db, "bob", "Same source name", topic)
			if alice.ID == bob.ID || alice.ID == catalog.ID {
				t.Fatal("fixed clock and identical feed URL collided across owners")
			}
			report := article("https://example.com/shared-story", "Atlas releases an open language model for developers")
			importReport := func(source domain.Source, connection domain.Connection, body string) {
				t.Helper()
				value := report
				value.AcquisitionScope = "forged-scope"
				value.Excerpt = body
				if _, err := db.ImportSource(ctx, source, []domain.Connection{connection}, []domain.Article{value}, 0, now); err != nil {
					t.Fatal(err)
				}
			}
			if privateFirst {
				importReport(alice, aliceConnection, "ALICE evidence has private specifications.")
				importReport(catalog, catalogConnection, "CATALOG evidence has shared specifications.")
			} else {
				importReport(catalog, catalogConnection, "CATALOG evidence has shared specifications.")
				importReport(alice, aliceConnection, "ALICE evidence has private specifications.")
			}
			all, err := db.Stories(ctx)
			if err != nil || len(all) != 2 {
				t.Fatal("cross-scope headlines merged", all, err)
			}
			initial := map[string]domain.Story{}
			for _, story := range all {
				initial[story.AcquisitionScope] = story
			}
			channel := domain.DefaultChannel()
			channel.ID, channel.OwnerID = "alice-station", "alice"
			channel, err = db.EnsureChannel(ctx, channel)
			if err != nil {
				t.Fatal(err)
			}
			segment := domain.Segment{ID: "alice-immutable", ChannelID: channel.ID, StoryID: initial["alice"].ID, StoryVersion: initial["alice"].Version, CacheKey: "alice-key", Sources: initial["alice"].Sources, CreatedAt: now}
			show := domain.Show{ID: "alice-show", ChannelID: channel.ID, CreatedAt: now, Items: []domain.ShowItem{{SegmentID: segment.ID, StoryID: segment.StoryID}}}
			if err := db.Publish(ctx, show, []domain.Segment{segment}); err != nil {
				t.Fatal(err)
			}
			importReport(bob, bobConnection, "BOB evidence must not replace ALICE or CATALOG bodies.")
			importReport(bob, bobConnection, "BOB correction adds a distinct technical specification.")
			for scope, before := range initial {
				after, err := db.Story(ctx, before.ID)
				if err != nil || domain.JSONHash(before) != domain.JSONHash(after) {
					t.Fatalf("other-owner import changed %q reporting/development/age: %+v %v", scope, after, err)
				}
			}
			for _, owner := range []string{"", "alice", "bob"} {
				id := domain.Hash(report.URL)
				if owner != "" {
					id = domain.Hash("report", owner, report.URL)
				}
				stored, err := db.Report(ctx, id)
				if err != nil || stored.Report.AcquisitionScope != owner || stored.Report.ID != id {
					t.Fatal("scope report identity was not derived from live source", stored, err)
				}
				wantVersions := 1
				if owner == "bob" {
					wantVersions = 2
				}
				if len(stored.Versions) != wantVersions {
					t.Fatal("report history crossed owner boundary", stored)
				}
			}
			all, _ = db.Stories(ctx)
			for _, owner := range []string{"", "alice", "bob"} {
				station := domain.DefaultChannel()
				station.OwnerID = owner
				visible, err := db.ScopeStories(ctx, station, all)
				if err != nil {
					t.Fatal(err)
				}
				want := 2
				if owner == "" {
					want = 1
				}
				if len(visible) != want {
					t.Fatal("implicit scope escaped ownership", owner, visible)
				}
				station.SourceIDs = []string{alice.ID}
				visible, err = db.ScopeStories(ctx, station, all)
				if err != nil || (owner == "alice" && len(visible) != 1) || (owner != "alice" && len(visible) != 0) {
					t.Fatal("explicit source selection escaped owner", owner, visible, err)
				}
				station.SourceIDs = []string{}
				visible, err = db.ScopeStories(ctx, station, all)
				if err != nil || len(visible) != 0 {
					t.Fatal("explicit empty source selection admitted reporting", visible, err)
				}
			}
			old, _ := db.Segment(ctx, segment.ID)
			oldShow, _ := db.Show(ctx, show.ID)
			if domain.JSONHash(old) != domain.JSONHash(segment) || domain.JSONHash(oldShow) != domain.JSONHash(show) {
				t.Fatal("owned reimport rewrote immutable publication history")
			}
		})
	}
}

func TestOwnedSourceLimitConcurrentNamesOwnershipAndScheduleFloors(t *testing.T) {
	ctx, db := context.Background(), database(t)
	var wg sync.WaitGroup
	results := make(chan error, 24)
	for i := range 24 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := db.SaveSource(ctx, domain.Source{OwnerID: "alice", Name: fmt.Sprintf("source-%d", i), Kind: "rss", URL: "https://example.com/rss", Access: "public", Enabled: true}, 0, now)
			results <- err
		}(i)
	}
	wg.Wait()
	close(results)
	enabled, rejected := 0, 0
	for err := range results {
		if err == nil {
			enabled++
		} else if errors.Is(err, store.ErrSourceLimit) {
			rejected++
		} else {
			t.Fatal(err)
		}
	}
	if enabled != domain.OwnedSourceLimit || rejected != 24-domain.OwnedSourceLimit {
		t.Fatal("source limit was not enforced atomically", enabled, rejected)
	}
	sources, _ := db.Sources(ctx)
	source := sources[0]
	forged := source
	forged.OwnerID = "bob"
	if _, err := db.SaveSource(ctx, forged, source.Version, now); !errors.Is(err, store.ErrConflict) {
		t.Fatal("source ownership transfer was accepted", err)
	}
	other, err := db.SaveSource(ctx, domain.Source{OwnerID: "bob", Name: source.Name, Kind: "rss", URL: source.URL, Access: "public", Enabled: true}, 0, now)
	if err != nil || source.ID == other.ID {
		t.Fatal("name/URL leaked across owner or ID was not random", other, err)
	}
	topic, err := db.SaveTopic(ctx, domain.Topic{Name: "Topic", Enabled: true}, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	connection := domain.Connection{SourceID: source.ID, TopicID: topic.ID, IntervalMinutes: 1, Enabled: true}
	if _, err := db.SaveConnection(ctx, connection, 0, now); err == nil {
		t.Fatal("owned connector interval bypassed minimum")
	}
	connection.IntervalMinutes = 30
	connection, err = db.SaveConnection(ctx, connection, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.BeginFetch(ctx, source, []domain.Connection{connection}, now); err != nil {
		t.Fatal(err)
	}
	source.Name += " edited"
	source, err = db.SaveSource(ctx, source, source.Version, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	connections, _ := db.Connections(ctx)
	connection = connections[0]
	if !connection.NextDue.Equal(now.Add(30*time.Minute)) || !connection.LastAttempt.Equal(now) {
		t.Fatal("source edit cleared schedule floor", connection)
	}
	connection.IntervalMinutes = 15
	connection, err = db.SaveConnection(ctx, connection, connection.Version, now.Add(2*time.Minute))
	if err != nil || !connection.NextDue.Equal(now.Add(30*time.Minute)) {
		t.Fatal("connection edit renewed acquisition opportunity", connection, err)
	}
}

func TestLegacyDirectImportScopeAndOwnedConnectorSharedReportIdentity(t *testing.T) {
	ctx, db := context.Background(), database(t)
	report := article("https://example.com/unassociated", "Legacy direct imported catalog evidence")
	report.AcquisitionScope = "forged-owner"
	if _, err := db.Import(ctx, []domain.Article{report}, now); err != nil {
		t.Fatal(err)
	}
	all, _ := db.Stories(ctx)
	legacy := domain.DefaultChannel()
	visible, err := db.ScopeStories(ctx, legacy, all)
	if err != nil || len(visible) != 1 || visible[0].AcquisitionScope != "" || visible[0].Sources[0].ID != domain.Hash(report.URL) {
		t.Fatal("direct import invented owned attribution or lost catalog fallback", visible, err)
	}
	legacy.SourceIDs = []string{}
	visible, err = db.ScopeStories(ctx, legacy, all)
	if err != nil || len(visible) != 0 {
		t.Fatal("explicit empty inherited legacy direct evidence", visible, err)
	}
	topic, err := db.SaveTopic(ctx, domain.Topic{Name: "All", Enabled: true}, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	first, a := scopedSourceFixture(t, db, "alice", "Alice first", topic)
	second, b := scopedSourceFixture(t, db, "alice", "Alice second", topic)
	for _, pair := range []struct {
		source     domain.Source
		connection domain.Connection
	}{{first, a}, {second, b}} {
		if _, err := db.ImportSource(ctx, pair.source, []domain.Connection{pair.connection}, []domain.Article{report}, 0, now); err != nil {
			t.Fatal(err)
		}
	}
	stored, err := db.Report(ctx, domain.Hash("report", "alice", report.URL))
	if err != nil || len(stored.Sources) != 2 || len(stored.Versions) != 1 {
		t.Fatal("same-owner connectors failed to share one report", stored, err)
	}
}

func TestOwnedConnectorConfigurationCannotReclassifyUnassociatedCatalogReporting(t *testing.T) {
	ctx, db := context.Background(), database(t)
	topic, err := db.SaveTopic(ctx, domain.Topic{Name: "Research", Enabled: true}, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Import(ctx, []domain.Article{article("https://example.com/catalog-direct", "Atlas research changes catalog deployment choices")}, now); err != nil {
		t.Fatal(err)
	}
	before, _ := db.Stories(ctx)
	owned, connection := scopedSourceFixture(t, db, "alice", "Private configuration", topic)
	owned.Name = "Private edited configuration"
	owned, err = db.SaveSource(ctx, owned, owned.Version, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	connections, _ := db.Connections(ctx)
	connection = connections[0]
	connection.Enabled = false
	if _, err := db.SaveConnection(ctx, connection, connection.Version, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	after, _ := db.Stories(ctx)
	if domain.JSONHash(before) != domain.JSONHash(after) {
		t.Fatal("private connector configuration changed catalog labels/development/date", before, after)
	}
	versions, err := db.Versions(ctx, before[0].ID)
	if err != nil || len(versions) != 1 {
		t.Fatal("private connector configuration created catalog revision", versions, err)
	}
}

func TestLatestConnectionFetchRequiresCurrentSourceAndConnectionSnapshots(t *testing.T) {
	ctx, db := context.Background(), database(t)
	topic, err := db.SaveTopic(ctx, domain.Topic{Name: "Topic", Enabled: true}, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	source, connection := scopedSourceFixture(t, db, "alice", "Private RSS", topic)
	run, err := db.BeginFetch(ctx, source, []domain.Connection{connection}, now)
	if err != nil {
		t.Fatal(err)
	}
	run.Status = "success"
	if err := db.FinishFetch(ctx, run, []domain.Connection{connection}, now); err != nil {
		t.Fatal(err)
	}
	latest, err := db.LatestConnectionFetch(ctx, source.ID, topic.ID)
	if err != nil || latest.ID != run.ID || latest.Status != "success" {
		t.Fatal("current successful run missing", latest, err)
	}
	source.URL = "https://example.com/replacement.rss"
	source, err = db.SaveSource(ctx, source, source.Version, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.LatestConnectionFetch(ctx, source.ID, topic.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("old URL success proved new configuration health", err)
	}
	connections, _ := db.Connections(ctx)
	current := connections[0]
	if !current.LastSuccess.Equal(now) || !current.NextDue.Equal(now.Add(15*time.Minute)) {
		t.Fatal("health invalidation erased historical success or acquisition floor", current)
	}
	newRun, err := db.BeginFetch(ctx, source, []domain.Connection{current}, now.Add(15*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	latest, err = db.LatestConnectionFetch(ctx, source.ID, topic.ID)
	if err != nil || latest.ID != newRun.ID || latest.Status != "fetching" {
		t.Fatal("unfinished current check was not visible", latest, err)
	}
	newRun.Status = "success"
	if err := db.FinishFetch(ctx, newRun, []domain.Connection{current}, now.Add(16*time.Minute)); err != nil {
		t.Fatal(err)
	}
	run.Status, run.Error = "superseded", "obsolete source result"
	if err := db.FinishFetch(ctx, run, []domain.Connection{connection}, now.Add(17*time.Minute)); err != nil {
		t.Fatal(err)
	}
	latest, err = db.LatestConnectionFetch(ctx, source.ID, topic.ID)
	if err != nil || latest.ID != newRun.ID || latest.Status != "success" {
		t.Fatal("obsolete completion replaced current health", latest, err)
	}
	connections, _ = db.Connections(ctx)
	current = connections[0]
	current.IntervalMinutes = 30
	if _, err := db.SaveConnection(ctx, current, current.Version, now.Add(18*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.LatestConnectionFetch(ctx, source.ID, topic.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("old connection snapshot proved changed schedule health", err)
	}
}
