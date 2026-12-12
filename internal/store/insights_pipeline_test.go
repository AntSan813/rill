package store

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/insights"
)

func seedInsightPipeline(t *testing.T) (*Store, insights.Query) {
	t.Helper()
	ctx := context.Background()
	db, err := Open(filepath.Join(t.TempDir(), "pipeline.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	from := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	w := insights.Query{From: from, To: from.AddDate(0, 0, 1), Actor: "administrator", Cohort: "real"}
	if err = db.EnsureListenerSchema(ctx, from); err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.db.Exec(query, args...); err != nil {
			t.Fatal(err, query)
		}
	}
	raw := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for _, c := range []domain.Channel{{ID: "a", Name: "Station A", OwnerID: "system", Visibility: "public"}, {ID: "hidden", Name: "Hidden station", OwnerID: "other-owner", Visibility: "private"}} {
		exec("INSERT INTO channels(id,version,data)VALUES(?,1,?)", c.ID, raw(c))
	}
	for _, id := range []string{"one", "two"} {
		exec("INSERT INTO topics(id,version,data)VALUES(?,1,?)", id, raw(domain.Topic{ID: id, Name: id}))
		exec("INSERT INTO sources(id,version,data)VALUES(?,1,?)", id, raw(domain.Source{ID: id, Name: id}))
	}
	exec(`INSERT INTO sources(id,version,data)VALUES('owned',1,'{"id":"owned","name":"Private source","owner_id":"other-owner"}')`)
	for _, s := range []domain.Story{{ID: "s1", Title: "One", FirstSeen: from}, {ID: "s2", Title: "Two", FirstSeen: from.Add(time.Hour)}, {ID: "s-hidden", ChannelID: "hidden", FirstSeen: from}, {ID: "s-to", FirstSeen: w.To}, {ID: "s-old", FirstSeen: from.Add(-time.Second)}} {
		exec("INSERT INTO stories(id,data)VALUES(?,?)", s.ID, raw(s))
		if s.ID == "s1" || s.ID == "s2" {
			topic := "one"
			if s.ID == "s2" {
				topic = "two"
			}
			exec("INSERT INTO story_topics(story_id,topic_id)VALUES(?,?)", s.ID, topic)
		}
	}
	for _, r := range []struct {
		id, source, scope string
		at                time.Time
	}{{"r1", "one", "", from}, {"r2", "two", "", from.Add(time.Hour)}, {"r-old", "one", "", from.Add(-time.Second)}, {"r-to", "one", "", w.To}, {"r-hidden", "owned", "other-owner", from}} {
		a := domain.Article{ID: r.id, Title: r.id, Publisher: "Publisher", RetrievedAt: r.at, AcquisitionScope: r.scope}
		exec("INSERT INTO articles(id,acquisition_scope,url,data)VALUES(?,?,?,?)", r.id, r.scope, "https://fixture.invalid/"+r.id, raw(a))
		exec("INSERT INTO report_versions(report_id,version,data)VALUES(?,1,?)", r.id, raw(a))
		exec("INSERT INTO source_reports(source_id,report_id)VALUES(?,?)", r.source, r.id)
		if r.source != "owned" {
			exec("INSERT INTO report_topics(report_id,source_id,topic_id)VALUES(?,?,?)", r.id, r.source, r.source)
		}
		if r.id == "r-old" {
			a.RetrievedAt = from.Add(time.Hour)
			exec("INSERT INTO report_versions(report_id,version,data)VALUES(?,2,?)", r.id, raw(a))
		}
	}
	exec("INSERT INTO story_reports(report_id,story_id)VALUES('r1','s1')")
	for _, j := range []struct {
		id, station, story, kind, model, state, weight string
		fit                                            bool
		at                                             time.Time
	}{{"j1", "a", "s1", "new", "m1", "succeeded", "segment", true, from}, {"j-latest", "a", "s1", "update", "m2", "succeeded", "skip", false, from.Add(time.Minute)}, {"j2", "a", "s2", "new", "m1", "succeeded", "deep", true, from.Add(time.Hour)}, {"j-hidden", "hidden", "s1", "secret", "secret", "succeeded", "deep", true, from}, {"j-attempt", "a", "s1", "new", "m1", "attempted", "deep", true, from}, {"j-to", "a", "s1", "new", "m1", "succeeded", "deep", true, w.To}} {
		exec("INSERT INTO story_judgments(cache_key,station_id,story_id,state,data)VALUES(?,?,?,?,?)", j.id, j.station, j.story, j.state, raw(domain.StoryJudgment{At: j.at, Fit: j.fit, Weight: j.weight, Kind: j.kind, Model: j.model}))
	}
	for _, s := range []domain.Segment{{ID: "g1", StoryID: "s1", ReportIDs: []string{"r-old"}, Format: "solo_reporter"}, {ID: "g2", StoryID: "s2", ReportIDs: []string{"r1"}, Format: "solo_reporter"}, {ID: "gc", StoryID: "s2"}, {ID: "gh", StoryID: "s1", Format: "secret"}, {ID: "gt", StoryID: "s1"}} {
		exec("INSERT INTO segments(id,story_id,story_version,cache_key,data)VALUES(?,?,1,?,?)", s.ID, s.StoryID, s.ID, raw(s))
	}
	for _, p := range []struct {
		station, segment, id string
		at                   time.Time
	}{{"a", "g1", "p1", from}, {"a", "g2", "p2", from.Add(2 * time.Hour)}, {"hidden", "gh", "ph", from}, {"a", "gt", "pt", w.To}} {
		exec("INSERT INTO station_segment_coverage(station_id,segment_id,publication_id,associated_at,data)VALUES(?,?,?,?,?)", p.station, p.segment, p.id, p.at.Format(sqlTimeLayout), raw(map[string]any{"provenance": "automatic"}))
	}
	exec("INSERT INTO station_publications(id,station_id,segment_id,story_id,data)VALUES('pc','a','gc','s2',?)", raw(map[string]any{"published_at": from.Add(3 * time.Hour)}))
	for _, o := range []struct {
		id, kind, status, code, station string
		created, closed                 time.Time
		input, result                   any
	}{{"parent", "station_preparation", "ready", "", "a", from.Add(-time.Hour), from, map[string]any{}, map[string]any{"composition_id": "d1", "segment_id": "g1"}}, {"d1", "dialogue", "done", "", "a", from, from.Add(time.Minute), map[string]any{"parent_id": "parent"}, nil}, {"d2", "dialogue", "failed", "provider_error", "a", from.Add(time.Hour), from.Add(2 * time.Hour), nil, nil}, {"d3", "dialogue", "failed", "editorial_review_rejected", "a", from, from, nil, nil}, {"d4", "dialogue", "running", "", "a", from, from, nil, nil}, {"old-closed", "dialogue", "interrupted", "workflow_interrupted", "a", from.Add(-time.Hour), from, nil, nil}, {"prep-failed", "station_preparation", "expired", "deadline", "a", from.Add(-time.Hour), from, nil, nil}, {"dh", "dialogue", "failed", "secret", "hidden", from, from, nil, nil}, {"dt", "dialogue", "failed", "to", "a", w.To, w.To, nil, nil}} {
		exec("INSERT INTO workflow_operations(id,kind,station_id,resource_id,status,created_at,data)VALUES(?,?,?,'s1',?,?,?)", o.id, o.kind, o.station, o.status, o.created.Format(sqlTimeLayout), raw(map[string]any{"updated_at": o.closed, "code": o.code, "input": o.input, "result": o.result}))
	}
	for i, f := range []struct {
		source, status string
		at             time.Time
		finished       bool
	}{{"one", "error", from, true}, {"two", "ok", from.Add(time.Hour), true}, {"one", "running", from, false}, {"owned", "error", from, true}, {"one", "error", w.To, true}} {
		v := map[string]any{"started_at": f.at, "status": f.status}
		if f.finished {
			v["finished_at"] = f.at.Add(time.Second)
		}
		exec("INSERT INTO fetch_runs(id,source_id,data)VALUES(?,?,?)", i+1, f.source, raw(v))
	}
	for _, c := range []struct {
		source, report, status, code string
		at                           time.Time
	}{{"one", "r1", "acquired", "", from}, {"two", "r2", "fetch_failed", "http_503", from}, {"owned", "r-hidden", "acquired", "", from}, {"one", "r-to", "acquired", "", w.To}} {
		exec("INSERT INTO fuller_evidence_attempts(source_id,report_id,checked_at_unix,checked_at,status,failure_code,policy_sha256,attempt_count)VALUES(?,?,?,?,?,?,'policy',1)", c.source, c.report, c.at.Unix(), c.at.Format(time.RFC3339Nano), c.status, c.code)
	}
	for i, f := range []struct {
		station, segment, kind, status string
		at                             time.Time
	}{{"a", "g1", "content", "open", from}, {"a", "g2", "playback", "resolved", from}, {"hidden", "gh", "audio", "open", from}, {"a", "gt", "other", "open", w.To}} {
		exec("INSERT INTO feedback_reports(id,station_id,segment_id,submitter_key,request_id,payload_hash,created_at,revision,status,data)VALUES(?,?,?,'PRIVATE-SUBMITTER',?,'hash',?,1,?,?)", fmt.Sprint("f", i), f.station, f.segment, fmt.Sprint(i), f.at.Format(sqlTimeLayout), f.status, raw(map[string]any{"category": f.kind, "text": "PRIVATE-FEEDBACK"}))
	}
	return db, w
}

func TestInsightPipelineMetricsBreakdownsAndRecords(t *testing.T) {
	db, w := seedInsightPipeline(t)
	ctx := context.Background()
	type expected struct {
		n, d, u, value float64
		count          int64
		records        int
		breakdowns     map[string]map[string][4]float64
	}
	// Breakdown expectations are numerator, denominator, unknown and count.
	cases := map[string]expected{
		"reports_imported":    {2, 0, 0, 2, 2, 2, map[string]map[string][4]float64{"source": {"one": {1, 0, 0, 1}, "two": {1, 0, 0, 1}}, "topic": {"one": {1, 0, 0, 1}, "two": {1, 0, 0, 1}}}},
		"reports_matched":     {1, 2, 0, .5, 2, 2, map[string]map[string][4]float64{"source": {"one": {1, 1, 0, 1}, "two": {0, 1, 0, 1}}, "topic": {"one": {1, 1, 0, 1}, "two": {0, 1, 0, 1}}}},
		"stories_new":         {2, 0, 0, 2, 2, 2, map[string]map[string][4]float64{"topic": {"one": {1, 0, 0, 1}, "two": {1, 0, 0, 1}}}},
		"stories_judged":      {2, 0, 0, 2, 2, 2, map[string]map[string][4]float64{"station": {"a": {2, 0, 0, 2}}, "kind": {"new": {1, 0, 0, 1}, "update": {1, 0, 0, 1}}, "model": {"m1": {1, 0, 0, 1}, "m2": {1, 0, 0, 1}}}},
		"stories_accepted":    {1, 2, 0, .5, 2, 2, map[string]map[string][4]float64{"station": {"a": {1, 2, 0, 2}}, "kind": {"new": {1, 1, 0, 1}, "update": {0, 1, 0, 1}}}},
		"scripts_started":     {4, 0, 0, 4, 4, 4, map[string]map[string][4]float64{"station": {"a": {4, 0, 0, 4}}, "outcome": {"done": {1, 0, 0, 1}, "failed": {1, 0, 0, 1}, "rejected": {1, 0, 0, 1}, "pending": {1, 0, 0, 1}}}},
		"scripts_passed":      {1, 3, 0, 1.0 / 3, 4, 4, map[string]map[string][4]float64{"station": {"a": {1, 3, 0, 4}}}},
		"segments_published":  {3, 0, 0, 3, 3, 3, map[string]map[string][4]float64{"station": {"a": {3, 0, 0, 3}}, "format": {"solo_reporter": {2, 0, 0, 2}, "unknown": {1, 0, 0, 1}}, "source": {"one": {2, 0, 0, 2}, "unknown": {1, 0, 0, 1}}}},
		"time_to_publish":     {2, 0, 1, 0, 2, 3, map[string]map[string][4]float64{"station": {"a": {2, 0, 1, 2}}, "source": {"one": {2, 0, 0, 2}, "unknown": {0, 0, 1, 0}}}},
		"operations_failed":   {3, 0, 0, 3, 3, 3, map[string]map[string][4]float64{"station": {"a": {3, 0, 0, 3}}, "kind": {"dialogue": {2, 0, 0, 2}, "station_preparation": {1, 0, 0, 1}}, "code": {"provider_error": {1, 0, 0, 1}, "workflow_interrupted": {1, 0, 0, 1}, "deadline": {1, 0, 0, 1}}}},
		"operations_rejected": {1, 0, 0, 1, 1, 1, map[string]map[string][4]float64{"station": {"a": {1, 0, 0, 1}}, "code": {"editorial_review_rejected": {1, 0, 0, 1}}}},
		"source_fetch_errors": {1, 2, 0, .5, 2, 2, map[string]map[string][4]float64{"source": {"one": {1, 1, 0, 1}, "two": {0, 1, 0, 1}}}},
		"capture_rate":        {1, 2, 0, .5, 2, 2, map[string]map[string][4]float64{"source": {"one": {1, 1, 0, 1}, "two": {0, 1, 0, 1}}, "code": {"unknown": {1, 1, 0, 1}, "http_503": {0, 1, 0, 1}}}},
		"reports_filed":       {2, 0, 0, 2, 2, 2, map[string]map[string][4]float64{"station": {"a": {2, 0, 0, 2}}, "kind": {"content": {1, 0, 0, 1}, "playback": {1, 0, 0, 1}}, "status": {"open": {1, 0, 0, 1}, "resolved": {1, 0, 0, 1}}}},
	}
	for id, want := range cases {
		t.Run(id, func(t *testing.T) {
			values, err := db.InsightMetrics(ctx, []string{id}, w, false, w.To)
			if err != nil {
				t.Fatal(err)
			}
			v := values[0]
			if v.Numerator != want.n || v.Denominator != want.d || v.Unknown != want.u || v.Count != want.count {
				t.Fatalf("totals %+v; want %+v", v, want)
			}
			m, _ := insights.Lookup(id)
			if !m.Percentile {
				if v.Value == nil || math.Abs(*v.Value-want.value) > 1e-10 {
					t.Fatal("value", v)
				}
			} else if v.Value != nil || v.Median != nil || v.P90 != nil || !v.SmallSample {
				t.Fatal("invented small percentiles", v)
			}
			for _, by := range m.Breakdowns {
				bs, err := db.InsightBreakdown(ctx, id, by, w)
				if err != nil {
					t.Fatal(err)
				}
				expected := want.breakdowns[by]
				if len(bs) != len(expected) {
					t.Fatalf("%s breakdown %+v want %+v", by, bs, expected)
				}
				var lastCount int64 = 1 << 60
				for _, b := range bs {
					want, ok := expected[b.Key]
					if !ok || b.Numerator != want[0] || b.Denominator != want[1] || b.Unknown != want[2] || float64(b.Count) != want[3] || b.Label == "" || b.Count > lastCount {
						t.Fatalf("%s row %+v", by, b)
					}
					lastCount = b.Count
					p, err := db.InsightRecords(ctx, id, w, by, b.Key, "", 100)
					if err != nil || len(p.Records) == 0 {
						t.Fatal("drilldown", by, b.Key, p, err)
					}
					if by == "source" && (id == "segments_published" || id == "time_to_publish") {
						source, label, recordCount := "one", "one", 2
						if b.Key == "unknown" {
							source, label, recordCount = "", "Unknown source", 1
						}
						if b.Label != label || len(p.Records) != recordCount {
							t.Fatal("publication source membership", id, b, p)
						}
						var n, d, u float64
						for _, record := range p.Records {
							if record.SourceID != source || (b.Key == "unknown" && record.PublicationID != "pc") || (b.Key == "one" && record.PublicationID != "p1" && record.PublicationID != "p2") {
								t.Fatal("source drill-down changed frozen evidence membership", id, b.Key, record)
							}
							n, d, u = n+record.Numerator, d+record.Denominator, u+record.Unknown
						}
						if n != b.Numerator || d != b.Denominator || u != b.Unknown {
							t.Fatal("source records do not justify known and unknown totals", id, b, n, d, u)
						}
					}
				}
			}
			p, err := db.InsightRecords(ctx, id, w, "", "", "", 100)
			if err != nil || len(p.Records) != want.records {
				t.Fatalf("records %+v %v want %d", p, err, want.records)
			}
			data, _ := json.Marshal(p)
			for _, private := range []string{"hidden", "PRIVATE-SUBMITTER", "PRIVATE-FEEDBACK", "r-to", "s-to", "j-to", `"dt"`, `"pt"`} {
				if strings.Contains(string(data), private) {
					t.Fatal("excluded record leaked", private, string(data))
				}
			}
			for _, r := range p.Records {
				if r.At.Before(w.From) || !r.At.Before(w.To) || r.ID == "" || r.Kind == "" {
					t.Fatal("record boundary/identity", r)
				}
			}
			if id == "time_to_publish" {
				samples := map[float64]bool{}
				for _, r := range p.Records {
					if r.Value != nil {
						samples[*r.Value] = true
					}
				}
				if !samples[1000] || !samples[7200000] {
					t.Fatal("small sample values", samples)
				}
			}
		})
	}
}

func TestInsightRecordsPaginationAndStationAttribution(t *testing.T) {
	db, w := seedInsightPipeline(t)
	ctx := context.Background()
	all := []insights.Record{}
	cursor := ""
	for {
		p, err := db.InsightRecords(ctx, "scripts_started", w, "", "", cursor, 1)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, p.Records...)
		if p.NextCursor == "" {
			break
		}
		if p.NextCursor == cursor {
			t.Fatal("cursor stuck")
		}
		cursor = p.NextCursor
	}
	if len(all) != 4 {
		t.Fatal(all)
	}
	seen := map[string]bool{}
	for _, r := range all {
		if seen[r.ID] {
			t.Fatal("duplicate", r)
		}
		seen[r.ID] = true
	}
	changed := w
	changed.Cohort = "all"
	if _, err := db.InsightRecords(ctx, "scripts_started", changed, "", "", cursor, 1); err != insights.ErrQuery {
		t.Fatal("unbound cursor", err)
	}
	w.Station = "a"
	for _, id := range []string{"reports_imported", "reports_matched", "stories_new", "source_fetch_errors", "capture_rate"} {
		v, err := db.InsightMetrics(ctx, []string{id}, w, false, w.To)
		if err != nil || v[0].Value != nil || v[0].Reason != "not_station_attributable" {
			t.Fatal(id, v, err)
		}
	}
	w.Station = "hidden"
	if _, err := db.InsightMetrics(ctx, []string{"segments_published"}, w, false, w.To); err != ErrNotFound {
		t.Fatal("hidden filter", err)
	}
}

func TestInsightEveryRecordResponseProtectsListenerIdentity(t *testing.T) {
	f := seedInsightListening(t)
	for _, cohort := range []string{"real", "all"} {
		w := f.window
		w.Cohort = cohort
		for _, m := range insights.Catalog() {
			p, err := f.db.InsightRecords(context.Background(), m.ID, w, "", "", "", 100)
			if err != nil {
				t.Fatal(m.ID, err)
			}
			raw, _ := json.Marshal(p)
			for _, id := range f.private {
				if strings.Contains(string(raw), id) {
					t.Fatalf("%s exposed identity %q: %s", m.ID, id, raw)
				}
			}
		}
	}
}

func TestInsightReportSummariesPreserveExactWindowsAndCurrentMatching(t *testing.T) {
	db, w := seedInsightPipeline(t)
	ctx := context.Background()
	// Several reports share one fetch clock; nanosecond edge observations also
	// exercise the coarse SQL range and exact Go range together.
	for i, at := range []time.Time{w.From, w.From, w.From.Add(-time.Nanosecond), w.To.Add(-time.Nanosecond), w.To, w.From.Add(time.Hour).In(time.FixedZone("offset", 3600))} {
		id := fmt.Sprint("summary-", i)
		a := domain.Article{ID: id, RetrievedAt: at}
		raw, _ := json.Marshal(a)
		if _, err := db.db.Exec("INSERT INTO articles(id,url,data)VALUES(?,?,?)", id, "https://fixture.invalid/"+id, string(raw)); err != nil {
			t.Fatal(err)
		}
		if _, err := db.db.Exec("INSERT INTO report_versions(report_id,version,data)VALUES(?,1,?)", id, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	assert := func(q insights.Query, n, d float64) {
		t.Helper()
		got, err := db.InsightMetrics(ctx, []string{"reports_imported", "reports_matched"}, q, false, q.To)
		if err != nil {
			t.Fatal(err)
		}
		if got[0].Numerator != d || got[0].Count != int64(d) || got[1].Numerator != n || got[1].Denominator != d {
			t.Fatalf("exact report window: %+v; matched %g / imported %g", got, n, d)
		}
		page, err := db.InsightRecords(ctx, "reports_imported", q, "", "", "", 100)
		if err != nil || len(page.Records) != int(d) {
			t.Fatal("exact page differs", page, err)
		}
		for _, r := range page.Records {
			if r.At.Before(q.From) || !r.At.Before(q.To) {
				t.Fatal("exact report boundary", r)
			}
		}
	}
	assert(w, 1, 6)
	if _, err := db.db.Exec("INSERT INTO story_reports(report_id,story_id)VALUES('summary-0','s1')"); err != nil {
		t.Fatal(err)
	}
	assert(w, 2, 6)
	w.From = w.To.Add(-time.Nanosecond)
	assert(w, 0, 1)
}

func TestInsightPublicationUsesEarliestExactRetrievalClock(t *testing.T) {
	db, w := seedInsightPipeline(t)
	for _, row := range []struct {
		id     string
		offset time.Duration
	}{{"nano-later", 100 * time.Nanosecond}, {"nano-earlier", 50 * time.Nanosecond}} {
		a := domain.Article{ID: row.id, RetrievedAt: w.From.Add(row.offset)}
		raw, _ := json.Marshal(a)
		if _, err := db.db.Exec("INSERT INTO articles(id,url,data)VALUES(?,?,?)", row.id, "https://fixture.invalid/"+row.id, string(raw)); err != nil {
			t.Fatal(err)
		}
		if _, err := db.db.Exec("INSERT INTO report_versions(report_id,version,data)VALUES(?,1,?)", row.id, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	s := domain.Segment{ID: "nano-g", StoryID: "s1", ReportIDs: []string{"nano-later", "nano-earlier"}}
	raw, _ := json.Marshal(s)
	if _, err := db.db.Exec("INSERT INTO segments(id,story_id,story_version,cache_key,data)VALUES('nano-g','s1',1,'nano-g',?)", string(raw)); err != nil {
		t.Fatal(err)
	}
	at := w.From.Add(time.Hour)
	if _, err := db.db.Exec("INSERT INTO station_segment_coverage(station_id,segment_id,publication_id,associated_at,data)VALUES('a','nano-g','nano-p',?,'{}')", at.Format(sqlTimeLayout)); err != nil {
		t.Fatal(err)
	}
	page, err := db.InsightRecords(context.Background(), "time_to_publish", w, "", "", "", 100)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range page.Records {
		if r.ID == "nano-p" {
			found = true
			if r.RetrievedAt == nil || !r.RetrievedAt.Equal(w.From.Add(50*time.Nanosecond)) || r.Value == nil || *r.Value != float64(time.Hour-50*time.Nanosecond)/float64(time.Millisecond) {
				t.Fatal("lost exact earliest clock", r)
			}
		}
	}
	if !found {
		t.Fatal("missing publication")
	}
}

// Supported recovery sequence: dialogue reaches done, preparation fails before
// publication, a new preparation generation reuses the done dialogue.
func TestInsightScriptsPassedIncludesPublishedPreparationRetry(t *testing.T) {
	db, w := seedInsightPipeline(t)
	ctx := context.Background()
	for _, q := range []string{"DELETE FROM workflow_operations"} {
		if _, err := db.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	raw := func(v any) json.RawMessage { b, _ := json.Marshal(v); return b }
	parent, _, err := db.EnsureWorkflow(ctx, domain.WorkflowOperation{ID: "prep", Kind: "station_preparation", StationID: "a", ResourceID: "s1", CreatedAt: w.From, Deadline: w.From.Add(time.Hour), Input: raw(map[string]string{})})
	if err != nil {
		t.Fatal(err)
	}
	child, _, err := db.EnsureWorkflow(ctx, domain.WorkflowOperation{ID: "dialogue", Kind: "dialogue", StationID: "a", ResourceID: "s1", CreatedAt: w.From, Deadline: w.From.Add(time.Hour), Input: raw(map[string]string{"parent_id": parent.ID})})
	if err != nil {
		t.Fatal(err)
	}
	if err = db.SetWorkflowState(ctx, child.ID, "done", "review", "", raw(map[string]string{"review": "model-reviewed"}), w.From.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err = db.SetWorkflowState(ctx, parent.ID, "failed", "planning", "provider_error", raw(map[string]string{"composition_id": child.ID}), w.From.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	resumed, _, err := db.RetryWorkflow(ctx, parent.ID, w.From.Add(3*time.Minute), w.From.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	reused, created, err := db.EnsureWorkflow(ctx, domain.WorkflowOperation{ID: child.ID, Kind: "dialogue", StationID: "a", ResourceID: "s1", CreatedAt: w.From.Add(4 * time.Minute), Deadline: w.From.Add(time.Hour), Input: raw(map[string]string{"parent_id": resumed.ID})})
	if err != nil || created || reused.ID != child.ID || reused.Status != "done" {
		t.Fatalf("reused=%+v created=%v err=%v", reused, created, err)
	}
	// g1 is an existing immutable publication in the seeded fixture.
	if err = db.SetWorkflowState(ctx, resumed.ID, "ready", "recording", "", raw(map[string]string{"composition_id": child.ID, "segment_id": "g1", "show_id": "show"}), w.From.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	got, err := db.InsightMetrics(ctx, []string{"scripts_passed"}, w, false, w.To)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Numerator != 1 || got[0].Denominator != 1 {
		t.Fatalf("published reused dialogue should be 1/1, got %+v", got[0].Snapshot)
	}
}

func TestInsightPipelineKeysetPagesRetainDistinctAuthorizedRecords(t *testing.T) {
	db, w := seedInsightPipeline(t)
	ctx := context.Background()
	// Report/topic links may repeat a topic through two sources. SQL paging must
	// retain one report per topic; hidden judgments also precede visible rows.
	if _, err := db.db.Exec(`INSERT INTO source_reports(source_id,report_id)VALUES('two','r1');INSERT INTO report_topics(report_id,source_id,topic_id)VALUES('r1','two','one')`); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"reports_imported", "reports_matched", "stories_new", "stories_judged", "stories_accepted", "scripts_started", "scripts_passed", "segments_published", "time_to_publish", "operations_failed", "operations_rejected", "source_fetch_errors", "capture_rate", "reports_filed"} {
		t.Run(id, func(t *testing.T) {
			m, _ := insights.Lookup(id)
			dimensions := []string{""}
			dimensions = append(dimensions, m.Breakdowns...)
			for _, by := range dimensions {
				keys := []string{""}
				if by != "" {
					rows, err := db.InsightBreakdown(ctx, id, by, w)
					if err != nil {
						t.Fatal(err)
					}
					keys = nil
					for _, r := range rows {
						keys = append(keys, r.Key)
					}
				}
				for _, key := range keys {
					all, err := db.InsightRecords(ctx, id, w, by, key, "", 100)
					if err != nil {
						t.Fatal(err)
					}
					cursor := ""
					got := []insights.Record{}
					seen := map[string]bool{}
					for range 20 {
						page, err := db.InsightRecords(ctx, id, w, by, key, cursor, 1)
						if err != nil {
							t.Fatal(err)
						}
						for _, r := range page.Records {
							if seen[r.ID] {
								t.Fatal("duplicate keyset record", r)
							}
							seen[r.ID] = true
							got = append(got, r)
						}
						if page.NextCursor == "" {
							break
						}
						if page.NextCursor == cursor {
							t.Fatal("stuck cursor")
						}
						cursor = page.NextCursor
					}
					if !reflect.DeepEqual(got, all.Records) {
						t.Fatalf("%s=%s keyset records %+v; expected %+v", by, key, got, all.Records)
					}
				}
			}
		})
	}
	// The repeated topic relationship cannot count or page the same report twice.
	page, err := db.InsightRecords(ctx, "reports_imported", w, "topic", "one", "", 100)
	if err != nil || len(page.Records) != 1 || page.Records[0].ReportID != "r1" {
		t.Fatal("topic link duplicated report", page, err)
	}
}

func TestInsightScriptsPassedUsesExactSameStationCompositionOnce(t *testing.T) {
	db, w := seedInsightPipeline(t)
	ctx := context.Background()
	raw := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	// A second preparation for d1 publishes the same segment; it is still one
	// dialogue. A hidden station's result must not mark station A's d2 published.
	for _, p := range []struct{ id, station, composition, segment string }{
		{"second-success", "a", "d1", "g1"},
		{"wrong-station", "hidden", "d2", "gh"},
		{"different-composition", "a", "not-d2", "g2"},
	} {
		_, err := db.db.Exec(`INSERT INTO workflow_operations(id,kind,station_id,resource_id,status,created_at,data)VALUES(?,'station_preparation',?,'s1','ready',?,?)`, p.id, p.station, w.From.Format(sqlTimeLayout), raw(map[string]any{"updated_at": w.From, "result": map[string]string{"composition_id": p.composition, "segment_id": p.segment}}))
		if err != nil {
			t.Fatal(err)
		}
	}
	values, err := db.InsightMetrics(ctx, []string{"scripts_passed"}, w, false, w.To)
	if err != nil || values[0].Numerator != 1 || values[0].Denominator != 3 || values[0].Count != 4 {
		t.Fatal(values, err)
	}
	records, err := db.InsightRecords(ctx, "scripts_passed", w, "", "", "", 100)
	if err != nil || len(records.Records) != 4 {
		t.Fatal(records, err)
	}
	for _, r := range records.Records {
		if r.Published == nil || *r.Published != (r.OperationID == "d1") {
			t.Fatal("inexact publication evidence", r)
		}
	}
}
