package store_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
)

func TestLatestConnectionFetchesMatchesSingleReads(t *testing.T) {
	ctx, db := context.Background(), database(t)
	topics := make([]domain.Topic, 2)
	for i, name := range []string{"First", "Second"} {
		var err error
		topics[i], err = db.SaveTopic(ctx, domain.Topic{Name: name, Enabled: true}, 0, now)
		if err != nil {
			t.Fatal(err)
		}
	}
	source, first := scopedSourceFixture(t, db, "alice", "Alice feed", topics[0])
	second, err := db.SaveConnection(ctx, domain.Connection{SourceID: source.ID, TopicID: topics[1].ID, Enabled: true, IntervalMinutes: 15}, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	otherSource, other := scopedSourceFixture(t, db, "bob", "Bob feed", topics[0])
	_, noRun := scopedSourceFixture(t, db, "carol", "Unchecked feed", topics[0])
	requested := []domain.Connection{first, second, other, noRun, first, {SourceID: "missing-source", TopicID: first.TopicID}, {SourceID: source.ID, TopicID: "missing-topic"}}
	check := func(want map[store.ConnectionKey]int64) {
		t.Helper()
		batch, err := db.LatestConnectionFetches(ctx, requested)
		if err != nil {
			t.Fatal(err)
		}
		if len(batch) != len(want) {
			t.Fatalf("batch returned %d pairs, want %d: %+v", len(batch), len(want), batch)
		}
		for _, connection := range requested {
			key := store.ConnectionKey{SourceID: connection.SourceID, TopicID: connection.TopicID}
			single, err := db.LatestConnectionFetch(ctx, key.SourceID, key.TopicID)
			if errors.Is(err, store.ErrNotFound) {
				if batch[key] != nil || want[key] != 0 {
					t.Fatalf("missing pair %+v has batch=%+v want=%d", key, batch[key], want[key])
				}
				continue
			}
			if err != nil || batch[key] == nil || !reflect.DeepEqual(*batch[key], single) || single.ID != want[key] {
				t.Fatalf("pair %+v: batch=%+v single=%+v error=%v want ID=%d", key, batch[key], single, err, want[key])
			}
		}
	}
	begin := func(source domain.Source, connections []domain.Connection, at time.Time) domain.FetchRun {
		t.Helper()
		run, err := db.BeginFetch(ctx, source, connections, at)
		if err != nil {
			t.Fatal(err)
		}
		return run
	}
	firstKey := store.ConnectionKey{SourceID: source.ID, TopicID: first.TopicID}
	secondKey := store.ConnectionKey{SourceID: source.ID, TopicID: second.TopicID}
	otherKey := store.ConnectionKey{SourceID: other.SourceID, TopicID: other.TopicID}
	shared := begin(source, []domain.Connection{first, second}, now)
	shared.Status = "success"
	if err := db.FinishFetch(ctx, shared, []domain.Connection{first, second}, now); err != nil {
		t.Fatal(err)
	}
	// An unfinished run with an older timestamp still wins by insertion ID,
	// but only for its own topic. The other account's same topic stays separate.
	newest := begin(source, []domain.Connection{first}, now.Add(-time.Hour))
	foreign := begin(otherSource, []domain.Connection{other}, now.Add(time.Hour))
	check(map[store.ConnectionKey]int64{firstKey: newest.ID, secondKey: shared.ID, otherKey: foreign.ID})

	// Replacing one connection invalidates only that pair, even when the caller
	// holds an old snapshot: latest matching uses the persisted versions.
	second.IntervalMinutes = 30
	second, err = db.SaveConnection(ctx, second, second.Version, now.Add(2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	check(map[store.ConnectionKey]int64{firstKey: newest.ID, otherKey: foreign.ID})
	replacement := begin(source, []domain.Connection{second}, now)
	check(map[store.ConnectionKey]int64{firstKey: newest.ID, secondKey: replacement.ID, otherKey: foreign.ID})

	source.URL = "https://example.com/replacement-feed"
	source, err = db.SaveSource(ctx, source, source.Version, now.Add(3*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	check(map[store.ConnectionKey]int64{otherKey: foreign.ID})
	connections, err := db.Connections(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, connection := range connections {
		if connection.SourceID == source.ID {
			if connection.TopicID == first.TopicID {
				first = connection
			} else if connection.TopicID == second.TopicID {
				second = connection
			}
		}
	}
	current := begin(source, []domain.Connection{first, second}, now)
	current.Status, current.Error = "error", "fixture failure"
	if err := db.FinishFetch(ctx, current, []domain.Connection{first, second}, now); err != nil {
		t.Fatal(err)
	}
	// Late obsolete runs cannot mask a current run, even with a higher ID.
	obsolete := source
	obsolete.Version--
	begin(obsolete, []domain.Connection{first, second}, now.Add(4*time.Hour))
	check(map[store.ConnectionKey]int64{firstKey: current.ID, secondKey: current.ID, otherKey: foreign.ID})
}

func TestLatestConnectionFetchesEmpty(t *testing.T) {
	var db store.Store
	values, err := db.LatestConnectionFetches(context.Background(), nil)
	if err != nil || values == nil || len(values) != 0 {
		t.Fatalf("empty batch = %+v, %v", values, err)
	}
}
