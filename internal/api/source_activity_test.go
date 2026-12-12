package api

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
)

func TestSourceConnectionHealthBatchParity(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "health-parity.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)
	topic, err := db.SaveTopic(ctx, domain.Topic{Name: "Health parity", Enabled: true}, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, status, wantConnection, wantCard string
		paused, noTopic, overdue               bool
		replaceSource, replaceConnection       bool
	}{
		{name: "paused", status: "fetching", paused: true, wantConnection: "checking", wantCard: "paused"},
		{name: "needs topic", noTopic: true, wantCard: "needs_topic"},
		{name: "waiting", wantConnection: "unknown", wantCard: "waiting"},
		{name: "checking", status: "fetching", wantConnection: "checking", wantCard: "checking"},
		{name: "failing", status: "error", wantConnection: "unavailable", wantCard: "failing"},
		{name: "healthy", status: "success", wantConnection: "healthy", wantCard: "healthy"},
		{name: "due exactly now", status: "success", overdue: true, wantConnection: "overdue", wantCard: "healthy"},
		{name: "replaced source", status: "success", replaceSource: true, wantConnection: "unknown", wantCard: "waiting"},
		{name: "replaced connection", status: "error", replaceConnection: true, wantConnection: "unknown", wantCard: "waiting"},
		{name: "superseded", status: "superseded", wantConnection: "unknown", wantCard: "waiting"},
	}
	type fixture struct {
		source      domain.Source
		connections []domain.Connection
	}
	fixtures := make([]fixture, len(tests))
	selected := []domain.Connection{}
	for i, tt := range tests {
		source, err := db.SaveSource(ctx, domain.Source{Name: tt.name, Kind: "rss", URL: fmt.Sprintf("https://fixture-%d.example/feed", i), Access: "public", Enabled: !tt.paused}, 0, now)
		if err != nil {
			t.Fatal(err)
		}
		fixtures[i].source = source
		if tt.noTopic {
			continue
		}
		connection, err := db.SaveConnection(ctx, domain.Connection{SourceID: source.ID, TopicID: topic.ID, Enabled: true, IntervalMinutes: 15}, 0, now)
		if err != nil {
			t.Fatal(err)
		}
		if tt.status != "" {
			at := now.Add(-time.Minute)
			if tt.overdue {
				at = now.Add(-15 * time.Minute)
			}
			run, err := db.BeginFetch(ctx, source, []domain.Connection{connection}, at)
			if err != nil {
				t.Fatal(err)
			}
			if tt.status != "fetching" {
				run.Status, run.Error = tt.status, "http_404"
				if err := db.FinishFetch(ctx, run, []domain.Connection{connection}, at.Add(time.Second)); err != nil {
					t.Fatal(err)
				}
			}
		}
		if tt.replaceSource {
			source.URL += "-replacement"
			fixtures[i].source, err = db.SaveSource(ctx, source, source.Version, now)
			if err != nil {
				t.Fatal(err)
			}
		}
		if tt.replaceConnection {
			connection.IntervalMinutes = 30
			if _, err := db.SaveConnection(ctx, connection, connection.Version, now); err != nil {
				t.Fatal(err)
			}
		}
	}
	connections, err := db.Connections(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for i := range fixtures {
		for _, connection := range connections {
			if connection.SourceID == fixtures[i].source.ID {
				fixtures[i].connections = append(fixtures[i].connections, connection)
				selected = append(selected, connection)
			}
		}
	}
	runs, err := db.LatestConnectionFetches(ctx, selected)
	if err != nil {
		t.Fatal(err)
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := fixtures[i]
			oldCards, batchCards := []cardConnection{}, []cardConnection{}
			for _, connection := range f.connections {
				var oldRun *domain.FetchRun
				run, err := db.LatestConnectionFetch(ctx, f.source.ID, connection.TopicID)
				if err == nil {
					oldRun = &run
				} else if !errors.Is(err, store.ErrNotFound) {
					t.Fatal(err)
				}
				oldHealth := sourceConnectionHealth(f.source, connection, oldRun, now)
				batchRun := runs[store.ConnectionKey{SourceID: connection.SourceID, TopicID: connection.TopicID}]
				batchHealth := sourceConnectionHealth(f.source, connection, batchRun, now)
				want := connectionHealth{SourceID: connection.SourceID, TopicID: connection.TopicID, State: tt.wantConnection, LastAttempt: connection.LastAttempt, LastSuccess: connection.LastSuccess, NextDue: connection.NextDue}
				if !reflect.DeepEqual(batchHealth, oldHealth) || !reflect.DeepEqual(batchHealth, want) {
					t.Fatalf("batch=%+v single=%+v want=%+v", batchHealth, oldHealth, want)
				}
				oldCards = append(oldCards, cardConnection{connectionHealth: oldHealth, Error: connection.Error})
				batchCards = append(batchCards, cardConnection{connectionHealth: batchHealth, Error: connection.Error})
			}
			oldSummary, batchSummary := sourceCardHealth(f.source, oldCards, true), sourceCardHealth(f.source, batchCards, true)
			if !reflect.DeepEqual(batchSummary, oldSummary) || batchSummary.State != tt.wantCard {
				t.Fatalf("batch=%+v single=%+v want card=%s", batchSummary, oldSummary, tt.wantCard)
			}
		})
	}
}

func TestSourceCardHealth(t *testing.T) {
	now := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)
	connection := func(state string, attempt, success time.Time) cardConnection {
		return cardConnection{connectionHealth: connectionHealth{State: state, LastAttempt: attempt, LastSuccess: success}, Error: "http_404"}
	}
	oldFailure := connection("unavailable", now.Add(-time.Hour), now.Add(-24*time.Hour))
	newSuccess := connection("healthy", now, now)
	newFailure := connection("unavailable", now.Add(time.Minute), now.Add(-2*time.Hour))
	tests := []struct {
		name        string
		enabled     bool
		connections []cardConnection
		showFailure bool
		want        sourceHealthSummary
	}{
		{"paused before no topics", false, nil, true, sourceHealthSummary{State: "paused"}},
		{"paused before checking", false, []cardConnection{connection("checking", now, now)}, true, sourceHealthSummary{State: "paused", LastSuccess: now}},
		{"no active topics", true, nil, true, sourceHealthSummary{State: "needs_topic"}},
		{"checking before failure", true, []cardConnection{newFailure, connection("checking", now, time.Time{})}, true, sourceHealthSummary{State: "checking", LastSuccess: newFailure.LastSuccess}},
		{"newest attempt failed", true, []cardConnection{newSuccess, newFailure}, true, sourceHealthSummary{State: "failing", LastSuccess: now, Failure: "http_404"}},
		{"catalog failure hidden", true, []cardConnection{newFailure}, false, sourceHealthSummary{State: "failing", LastSuccess: newFailure.LastSuccess}},
		{"older failure newer success", true, []cardConnection{oldFailure, newSuccess}, true, sourceHealthSummary{State: "healthy", LastSuccess: now}},
		{"healthy", true, []cardConnection{newSuccess}, true, sourceHealthSummary{State: "healthy", LastSuccess: now}},
		{"overdue remains healthy", true, []cardConnection{connection("overdue", now, now.Add(-time.Hour))}, true, sourceHealthSummary{State: "healthy", LastSuccess: now.Add(-time.Hour)}},
		{"waiting first check", true, []cardConnection{connection("unknown", time.Time{}, time.Time{})}, true, sourceHealthSummary{State: "waiting"}},
		{"waiting changed configuration retains success", true, []cardConnection{connection("unknown", now, now.Add(-time.Hour))}, true, sourceHealthSummary{State: "waiting", LastSuccess: now.Add(-time.Hour)}},
		{"maximum last success across connections", true, []cardConnection{newSuccess, connection("healthy", now.Add(-time.Hour), now.Add(time.Hour))}, true, sourceHealthSummary{State: "healthy", LastSuccess: now.Add(time.Hour)}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := sourceCardHealth(domain.Source{Enabled: test.enabled}, test.connections, test.showFailure)
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("health = %+v; want %+v", got, test.want)
			}
		})
	}
}

func TestActiveSourceConnection(t *testing.T) {
	for _, test := range []struct {
		name              string
		connectionEnabled bool
		topicEnabled      bool
	}{
		{"both enabled", true, true},
		{"disabled connection", false, true},
		{"disabled topic", true, false},
		{"both disabled", false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			connection := domain.Connection{TopicID: "topic", Enabled: test.connectionEnabled}
			if got := activeSourceConnection(connection, map[string]bool{"topic": test.topicEnabled}); got != (test.connectionEnabled && test.topicEnabled) {
				t.Fatalf("active = %v", got)
			}
		})
	}
	if activeSourceConnection(domain.Connection{TopicID: "missing", Enabled: true}, map[string]bool{}) {
		t.Fatal("a missing topic made a connection active")
	}
}

func TestSummarizeSourceItems(t *testing.T) {
	now := time.Date(2026, 10, 22, 12, 0, 0, 500_000_000, time.UTC)
	items := []store.SourceItem{}
	add := func(source, title string, at time.Time) {
		items = append(items, store.SourceItem{SourceID: source, Title: title, URL: "https://fixture.example/" + title, PublishedAt: at})
	}
	add("boundary", "exact-week", now.Add(-sourceRateWindow))
	add("boundary", "second-before-week", now.Add(-sourceRateWindow-time.Second))
	add("boundary", "nano-before-week", now.Add(-sourceRateWindow-time.Nanosecond))
	add("boundary", "nano-after-week", now.Add(-sourceRateWindow+time.Nanosecond))
	add("boundary", "exact-month", now.Add(-sourceActivityWindow))
	add("boundary", "nano-before-month", now.Add(-sourceActivityWindow-time.Nanosecond))
	add("boundary", "second-before-month", now.Add(-sourceActivityWindow-time.Second))
	for i := 0; i < sourceRecentItems+2; i++ {
		add("busy", fmt.Sprint(i), now.Add(-time.Duration(i)*time.Hour))
	}
	// Reverse the fixture to establish that input order is not authoritative.
	for left, right := 0, len(items)-1; left < right; left, right = left+1, right-1 {
		items[left], items[right] = items[right], items[left]
	}
	before := append([]store.SourceItem(nil), items...)
	got := summarizeSourceItems(items, now)
	boundary := got["boundary"]
	if boundary.Items7D != 2 || len(boundary.Recent) != 5 || !boundary.LatestAt.Equal(now.Add(-sourceRateWindow+time.Nanosecond)) {
		t.Fatalf("precise boundaries were not applied: %+v", boundary)
	}
	if boundary.Recent[4].Title != "exact-month" {
		t.Fatalf("month boundary missing or stale item kept: %+v", boundary.Recent)
	}
	busy := got["busy"]
	if busy.Items7D != sourceRecentItems+2 || len(busy.Recent) != sourceRecentItems || busy.Recent[0].Title != "0" || busy.Recent[sourceRecentItems-1].Title != "4" || !busy.LatestAt.Equal(now) {
		t.Fatalf("latest/recent order or count mismatch: %+v", busy)
	}
	if !reflect.DeepEqual(items, before) {
		t.Fatal("the summarizer changed its input")
	}
}
