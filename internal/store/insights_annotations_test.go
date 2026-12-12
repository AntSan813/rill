package store

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func annotationDatabase(t *testing.T) *Store {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "annotations.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestInsightAnnotationsConcurrentDeployRetriesRetainFirstMarker(t *testing.T) {
	db := annotationDatabase(t)
	ctx := context.Background()
	at := time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC)
	first, err := db.CreateInsightAnnotation(ctx, InsightAnnotationInput{Kind: "deploy", Label: "Release abc", Ref: "release.tar.gz"}, "admin-account", at)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			next, err := db.CreateInsightAnnotation(ctx, InsightAnnotationInput{Kind: "deploy", Label: "Retry label", Ref: "release.tar.gz"}, "different-account", at.Add(time.Minute))
			if err != nil || !reflect.DeepEqual(next, first) {
				t.Errorf("idempotent retry changed marker: %+v, %v", next, err)
			}
		}()
	}
	wg.Wait()
	var count int
	var creator string
	if err := db.db.QueryRow(`SELECT count(*),created_by FROM insight_annotations`).Scan(&count, &creator); err != nil || count != 1 || creator != "admin-account" {
		t.Fatal("retry changed persisted marker", count, creator, err)
	}
	for range 2 {
		if _, err := db.CreateInsightAnnotation(ctx, InsightAnnotationInput{Kind: "note", Label: "Same note", Ref: "release.tar.gz"}, "admin", at); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.db.QueryRow(`SELECT count(*) FROM insight_annotations`).Scan(&count); err != nil || count != 3 {
		t.Fatal("note references were incorrectly deduplicated", count, err)
	}
}

func TestInsightAnnotationsMergeLiveRevisionsAndExcludePrivateSourcesAndStations(t *testing.T) {
	db := annotationDatabase(t)
	ctx := context.Background()
	at := time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC)
	raw := func(value any) string {
		t.Helper()
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, station := range []struct{ id, owner, visibility string }{{"public", "other", "public"}, {"private", "other", "private"}, {"own", "admin", "private"}} {
		exec(`INSERT INTO channels(id,version,data) VALUES(?,1,?)`, station.id, raw(map[string]any{"id": station.id, "name": station.id, "owner_id": station.owner, "visibility": station.visibility}))
		exec(`INSERT INTO station_brief_revisions(station_id,revision,settings_version,saved_at,saved_by,origin,data) VALUES(?,1,1,?,'PRIVATE-EDITOR','owner','{}')`, station.id, at.Format(time.RFC3339Nano))
	}
	exec(`INSERT INTO system_settings(key,revision,data,updated_at) VALUES('production_models',1,'{}',?)`, at.Format(sqlTimeLayout))
	exec(`INSERT INTO system_settings_revisions(key,revision,data,actor_id,action,at,result) VALUES('production_models',2,'{"secret":"PRIVATE-MODELS"}','PRIVATE-EDITOR','update',?,'success')`, at.Format(sqlTimeLayout))
	exec(`INSERT INTO developer_settings_revisions(revision,data,actor_id,action,result) VALUES(2,?,'PRIVATE-EDITOR','update','success')`, raw(map[string]any{"updated_at": at, "secret": "PRIVATE-DEVELOPER"}))
	for _, source := range []struct{ id, owner string }{{"catalog", ""}, {"private-source", "other"}, {"own-source", "admin"}} {
		exec(`INSERT INTO sources(id,version,data) VALUES(?,1,?)`, source.id, raw(map[string]any{"id": source.id, "name": source.id, "owner_id": source.owner}))
		for _, kind := range []string{"source_saved", "connection_saved"} {
			exec(`INSERT INTO pipeline_events(at,kind,story_id,source_id,fetch_id,data) VALUES(?,?,'',?,0,'{"secret":"PRIVATE-EVENT"}')`, at.Format(sqlTimeLayout), kind, source.id)
		}
	}
	for _, markerAt := range []time.Time{at.Add(-time.Nanosecond), at, at.AddDate(0, 0, 1)} {
		if _, err := db.CreateInsightAnnotation(ctx, InsightAnnotationInput{Kind: "note", Label: "Boundary"}, "PRIVATE-EDITOR", markerAt); err != nil {
			t.Fatal(err)
		}
	}
	values, err := db.InsightAnnotations(ctx, "admin", at, at.AddDate(0, 0, 1))
	if err != nil || len(values) != 9 {
		t.Fatalf("live merge/bounds: %+v, %v", values, err)
	}
	encoded := raw(values)
	for _, private := range []string{"private", "PRIVATE-EDITOR", "PRIVATE-MODELS", "PRIVATE-DEVELOPER", "PRIVATE-EVENT"} {
		if strings.Contains(encoded, private) {
			t.Fatal("private configuration/identity appeared in projection", encoded)
		}
	}
	kinds := map[string]int{}
	for _, value := range values {
		kinds[value.Kind]++
	}
	if !reflect.DeepEqual(kinds, map[string]int{"note": 1, "brief": 2, "models": 1, "developer": 1, "sources": 4}) {
		t.Fatal("missing marker kinds", kinds)
	}
	var count int
	if err := db.db.QueryRow(`SELECT count(*) FROM insight_annotations`).Scan(&count); err != nil || count != 3 {
		t.Fatal("live revisions were copied into marker storage", count, err)
	}
	// A later immutable revision appears on the next read without rollup work.
	exec(`INSERT INTO system_settings_revisions(key,revision,data,actor_id,action,at,result) VALUES('production_models',3,'{}','PRIVATE-EDITOR','update',?,'success')`, at.Add(time.Minute).Format(sqlTimeLayout))
	next, err := db.InsightAnnotations(ctx, "admin", at, at.AddDate(0, 0, 1))
	if err != nil || len(next) != len(values)+1 {
		t.Fatal("revision markers were cached", next, err)
	}
}

func TestInsightAnnotationValidationAndUnicodeLengths(t *testing.T) {
	db := annotationDatabase(t)
	at := time.Now().UTC()
	for _, input := range []InsightAnnotationInput{
		{Kind: "brief", Label: "No"}, {Kind: "note", Label: " "},
		{Kind: "note", Label: strings.Repeat("界", 121)},
		{Kind: "deploy", Label: "Release", Ref: strings.Repeat("界", 201)},
		{Kind: "note", Label: "No clock", At: new(time.Time)},
	} {
		if _, err := db.CreateInsightAnnotation(context.Background(), input, "admin", at); !errors.Is(err, ErrInsightAnnotation) {
			t.Fatal("invalid input accepted", input, err)
		}
	}
	if _, err := db.CreateInsightAnnotation(context.Background(), InsightAnnotationInput{Kind: "note", Label: strings.Repeat("界", 120), Ref: strings.Repeat("界", 200)}, "admin", at); err != nil {
		t.Fatal("valid Unicode length rejected", err)
	}
}
