package editorial_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/feeds"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
)

func preparationPublisher(t *testing.T, handler http.HandlerFunc) *feeds.ArticlePreparation {
	t.Helper()
	publisher := httptest.NewServer(handler)
	t.Cleanup(publisher.Close)
	local, _ := url.Parse(publisher.URL)
	base := publisher.Client().Transport
	return &feeds.ArticlePreparation{Client: feeds.Client{ArticleLimits: feeds.FullerEvidenceLimits{HostInterval: time.Nanosecond}, Now: func() time.Time { return now }, HTTP: &http.Client{Transport: judgeTransport(func(r *http.Request) (*http.Response, error) {
		mapped := r.Clone(r.Context())
		mapped.URL.Scheme, mapped.URL.Host = local.Scheme, local.Host
		response, err := base.RoundTrip(mapped)
		if response != nil {
			response.Request = r
		}
		return response, err
	})}}}
}

func missingArticleStory(t *testing.T, db *store.Store, path string) (domain.Source, domain.Article) {
	t.Helper()
	ctx := context.Background()
	topic, err := db.SaveTopic(ctx, domain.Topic{Name: "Research", Enabled: true}, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	report := source(path, "Atlas releases an open language model for developers")
	connector := acquireScopedReport(t, db, "", path, topic, report)
	connector.FullerEvidence = &domain.FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{"example.com"}, PermissionNote: "Local synthetic article permission"}
	connector, err = db.SaveSource(ctx, connector, connector.Version, now)
	if err != nil {
		t.Fatal(err)
	}
	return connector, report
}

func TestArticlePreparationAcquiresBeforeJudgeAndWriter(t *testing.T) {
	for _, initial := range []string{"missing", "limit_reached"} {
		t.Run(initial, func(t *testing.T) {
			ctx := context.Background()
			db, p := setup(t)
			connector, report := missingArticleStory(t, db, "article-"+initial)
			if initial == "limit_reached" {
				report.FullerEvidence = &domain.FullerEvidence{Status: initial, FailureCode: "refresh_request_limit", SourceID: connector.ID, SourceVersion: connector.Version, PolicySHA256: connector.FullerEvidencePolicyHash(), CheckedAt: now}
				connections, _ := db.Connections(ctx)
				if _, err := db.ImportSource(ctx, connector, connections, []domain.Article{report}, 0, now); err != nil {
					t.Fatal(err)
				}
			}
			var calls atomic.Int32
			p.Articles = preparationPublisher(t, func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "text/html")
				_, _ = io.WriteString(w, "<article>"+richExplanationEvidence+"</article>")
			})
			probe := &explanationProbe{}
			p.Text = probe
			policy := p.Channel.CurationSettings()
			policy.MaxSegmentSeconds = 300
			p.Channel.Curation = &policy
			articleText := strings.Join(strings.Fields(richExplanationEvidence), " ")
			judgeCalls := attachJudge(t, db, p, func(string) string {
				saved, err := db.Report(ctx, domain.Hash(report.URL))
				if err != nil || saved.Report.FullerEvidence == nil || saved.Report.FullerEvidence.Text != articleText {
					t.Error("judge ran before article capture was persisted", saved, err)
				}
				return `{"fit":true,"weight":"segment","kind":"research","reason":"Substantive reported research."}`
			})
			pool, err := p.ListeningPool(ctx, "", false, now)
			if err != nil || len(pool) != 1 || calls.Load() != 0 {
				t.Fatal("read-only selection fetched a publisher", pool, err, calls.Load())
			}
			before := pool[0].Story
			prepared, err := p.PrepareListening(ctx, pool[0].CoverageID, "", false)
			if err != nil || len(*judgeCalls) != 1 || len(probe.requests) != 2 || calls.Load() != 1 {
				t.Fatal("explicit preparation did not acquire/judge/write once", err, len(*judgeCalls), len(probe.requests), calls.Load())
			}
			var input struct {
				Reports []struct {
					ArticleText string `json:"article_text"`
				} `json:"reports"`
			}
			if json.Unmarshal([]byte((*judgeCalls)[0].request["input"].(string)), &input) != nil || len(input.Reports) != 1 || input.Reports[0].ArticleText != articleText {
				t.Fatal("judge was not given the acquired text", input)
			}
			for _, request := range probe.requests {
				writing := request.Task == "dialogue"
				if strings.Contains(request.Instructions, "Length policy v1:") != writing || strings.Contains(request.Instructions, "Story weight: segment") != writing {
					t.Fatal("writer/reviewer did not separate length guidance", request.Task, request.Instructions)
				}
			}
			brief := probe.requests[0].Input.(providers.Brief)
			capture := brief.Story.Sources[0].FullerEvidence
			if capture == nil || capture.Text != articleText || brief.Story.Sources[0].Excerpt != report.Excerpt || prepared.Segment.EvidenceFingerprint == "" {
				t.Fatal("writer lost captured evidence/original feed excerpt", brief, prepared.Segment)
			}
			after, _ := db.Story(ctx, before.ID)
			if before.Development() != after.Development() || before.LatestPublishedAt != after.LatestPublishedAt || prepared.Candidate.CoverageID != pool[0].CoverageID {
				t.Fatal("capture manufactured new freshness or heard coverage", before, after, prepared.Candidate)
			}
			detail, _ := db.Report(ctx, domain.Hash(report.URL))
			if detail.Report.FullerEvidence.Status != "acquired" || len(detail.Versions) < 2 {
				t.Fatal("admin report/revisions did not show acquired", detail)
			}
			again, err := p.PrepareListening(ctx, pool[0].CoverageID, "", false)
			if err != nil || again.Segment.ID != prepared.Segment.ID || calls.Load() != 1 || len(*judgeCalls) != 1 || len(probe.requests) != 2 {
				t.Fatal("prepared publication was fetched or generated again", again, err)
			}
		})
	}
}

func TestArticlePreparationSlowPublisherStillWritesAfterStoryDeadline(t *testing.T) {
	ctx := context.Background()
	db, p := setup(t)
	connector, report := missingArticleStory(t, db, "slow-article")
	connections, _ := db.Connections(ctx)
	reports := []domain.Article{report}
	for _, path := range []string{"second", "third"} {
		copy := report
		copy.URL += "/" + path
		reports = append(reports, copy)
	}
	if _, err := db.ImportSource(ctx, connector, connections, reports, 0, now); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	p.Articles = preparationPublisher(t, func(_ http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		<-r.Context().Done()
	})
	probe := &explanationProbe{}
	p.Text = probe
	pool, err := p.ListeningPool(ctx, "", false, now)
	if err != nil || len(pool) != 1 || len(pool[0].Story.Sources) != 3 {
		t.Fatal("fixture did not group three reports", pool, err)
	}
	started := time.Now()
	prepared, err := p.PrepareListening(ctx, pool[0].CoverageID, "", false)
	elapsed := time.Since(started)
	if err != nil || prepared.Segment.ID == "" || elapsed < feeds.ArticlePreparationTimeout-time.Second || elapsed > feeds.ArticlePreparationTimeout+time.Second {
		t.Fatal("slow acquisition prevented prompt excerpt production", elapsed, err)
	}
	if calls.Load() != 2 || len(probe.requests) != 2 || !strings.Contains(probe.requests[0].Instructions, "Explain only supported context") {
		t.Fatal("publisher deadline/report bound did not preserve sparse writing", calls.Load(), probe.requests)
	}
	for _, report := range prepared.Segment.Sources {
		if report.FullerEvidence != nil && (report.FullerEvidence.HasText() || report.FullerEvidence.FailureCode != "transient_timeout" || report.FullerEvidence.AttemptCount != 1) {
			t.Fatal("slow capture replaced excerpt evidence or lost its dispatched timeout", report)
		}
	}
}

func TestArticlePreparationWriterFallbackForDisabledOrUnpermittedSource(t *testing.T) {
	for _, scenario := range []string{"policy disabled", "host blocked"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			db, p := setup(t)
			connector, _ := missingArticleStory(t, db, "permission")
			if scenario == "policy disabled" {
				connector.FullerEvidence.Enabled = false
			} else {
				connector.FullerEvidence.AllowedHosts = []string{"unpermitted.example"}
			}
			if _, err := db.SaveSource(ctx, connector, connector.Version, now); err != nil {
				t.Fatal(err)
			}
			var calls atomic.Int32
			p.Articles = preparationPublisher(t, func(w http.ResponseWriter, _ *http.Request) { calls.Add(1); w.WriteHeader(500) })
			probe := &explanationProbe{}
			p.Text = probe
			pool, err := p.ListeningPool(ctx, "", false, now)
			if err != nil || len(pool) != 1 {
				t.Fatal(pool, err)
			}
			prepared, err := p.PrepareListening(ctx, pool[0].CoverageID, "", false)
			if err != nil || prepared.Segment.ID == "" || calls.Load() != 0 || !strings.Contains(probe.requests[0].Instructions, "Explain only supported context") {
				t.Fatal("permission failure did not write promptly from excerpt", prepared, err, calls.Load())
			}
		})
	}
}

func TestArticlePreparationDefersUnrequestedJudgeUntilItsCapture(t *testing.T) {
	for _, initial := range []string{"missing", "limit_reached"} {
		t.Run(initial, func(t *testing.T) {
			ctx := context.Background()
			db, p := setup(t)
			_, first := missingArticleStory(t, db, "batch-first")
			topics, err := db.Topics(ctx)
			if err != nil {
				t.Fatal(err)
			}
			second := source("batch-second", "Researchers measure robot navigation limits")
			connector := acquireScopedReport(t, db, "", "batch-second", topics[0], second)
			connector.FullerEvidence = &domain.FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{"example.com"}, PermissionNote: "Fictional permission"}
			connector, err = db.SaveSource(ctx, connector, connector.Version, now)
			if err != nil {
				t.Fatal(err)
			}
			if initial == "limit_reached" {
				second.FullerEvidence = &domain.FullerEvidence{Status: initial, FailureCode: "refresh_request_limit", SourceID: connector.ID, SourceVersion: connector.Version, PolicySHA256: connector.FullerEvidencePolicyHash(), CheckedAt: now}
				connections, _ := db.Connections(ctx)
				if _, err = db.ImportSource(ctx, connector, connections, []domain.Article{second}, 0, now); err != nil {
					t.Fatal(err)
				}
			}
			var captures atomic.Int32
			p.Articles = preparationPublisher(t, func(w http.ResponseWriter, _ *http.Request) {
				captures.Add(1)
				w.Header().Set("Content-Type", "text/html")
				_, _ = io.WriteString(w, "<article>"+richExplanationEvidence+"</article>")
			})
			p.Text = &explanationProbe{}
			calls := attachJudge(t, db, p, func(title string) string {
				if title == second.Title {
					saved, err := db.Report(ctx, domain.Hash(second.URL))
					if err != nil || saved.Report.FullerEvidence == nil || !saved.Report.FullerEvidence.HasText() {
						return `{"fit":true,"weight":"skip","kind":"other","reason":"Thin fictional excerpt."}`
					}
				}
				return `{"fit":true,"weight":"segment","kind":"research","reason":"Substantive fictional reporting."}`
			})
			pool, err := p.ListeningPool(ctx, "", false, now)
			if err != nil || len(pool) != 2 {
				t.Fatal(pool, err)
			}
			var firstCoverage, secondCoverage string
			var secondSelection domain.Selection
			for _, candidate := range pool {
				if candidate.Title == first.Title {
					firstCoverage = candidate.CoverageID
				} else {
					secondCoverage, secondSelection = candidate.CoverageID, candidate.Selection
				}
			}
			if _, err = p.PrepareListening(ctx, firstCoverage, "", false); err != nil {
				t.Fatal(err)
			}
			if len(*calls) != 1 || (*calls)[0].title != first.Title || captures.Load() != 1 {
				t.Fatalf("unrequested missing article was judged before its acquisition: judgments=%d captures=%d", len(*calls), captures.Load())
			}
			pool, err = p.ListeningPool(ctx, "", false, now)
			found := false
			for _, candidate := range pool {
				if candidate.CoverageID == secondCoverage {
					found = candidate.Selection.Judgment == nil && candidate.Selection.Score == secondSelection.Score
				}
			}
			if err != nil || !found {
				t.Fatal("unrequested article lost eligibility or its existing score", pool, err)
			}
			if _, err = p.PrepareListening(ctx, secondCoverage, "", false); err != nil {
				t.Fatal("second article did not get its own capture/judgment", err)
			}
			if len(*calls) != 2 || (*calls)[1].title != second.Title || captures.Load() != 2 {
				t.Fatal("second preparation purchased an extra judgment or missed acquisition", len(*calls), captures.Load())
			}
		})
	}
}

func TestArticlePreparationConcurrentStationsReloadSharedSuccess(t *testing.T) {
	ctx := context.Background()
	db, first := setup(t)
	_, _ = missingArticleStory(t, db, "shared-success")
	channel := first.SnapshotChannel()
	channel.ID, channel.Name = "second-station", "Second station"
	channel, err := db.EnsureChannel(ctx, channel)
	if err != nil {
		t.Fatal(err)
	}
	firstWriter, secondWriter := &explanationProbe{}, &explanationProbe{}
	first.Text = firstWriter
	second := &editorial.Producer{Store: db, Text: secondWriter, Memory: first.Memory, Channel: channel, Now: first.Now}
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	var captures atomic.Int32
	first.Articles = preparationPublisher(t, func(w http.ResponseWriter, r *http.Request) {
		if captures.Add(1) == 1 {
			close(entered)
		}
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<article>"+richExplanationEvidence+"</article>")
	})
	second.Articles = first.Articles
	firstPool, err := first.ListeningPool(ctx, "", false, now)
	if err != nil || len(firstPool) != 1 {
		t.Fatal(firstPool, err)
	}
	secondPool, err := second.ListeningPool(ctx, "", false, now)
	if err != nil || len(secondPool) != 1 {
		t.Fatal(secondPool, err)
	}
	firstDone, secondDone := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := first.PrepareListening(ctx, firstPool[0].CoverageID, "", false)
		firstDone <- err
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		unblock()
		<-firstDone
		t.Fatal("first station did not begin acquisition")
	}
	go func() {
		_, err := second.PrepareListening(ctx, secondPool[0].CoverageID, "", false)
		secondDone <- err
	}()
	var early bool
	var secondErr error
	select {
	case secondErr = <-secondDone:
		early = true
	case <-time.After(75 * time.Millisecond):
	}
	unblock()
	firstErr := <-firstDone
	if !early {
		secondErr = <-secondDone
	}
	if early || firstErr != nil || secondErr != nil || captures.Load() != 1 {
		t.Fatal("concurrent station bypassed or repeated the shared successful fetch", early, firstErr, secondErr, captures.Load())
	}
	articleText := strings.Join(strings.Fields(richExplanationEvidence), " ")
	for _, writer := range []*explanationProbe{firstWriter, secondWriter} {
		if len(writer.requests) != 2 {
			t.Fatal("station did not write/review its exact publication", len(writer.requests))
		}
		brief := writer.requests[0].Input.(providers.Brief)
		if brief.Story.Sources[0].FullerEvidence == nil || brief.Story.Sources[0].FullerEvidence.Text != articleText {
			t.Fatal("station wrote from an excerpt instead of reloading persisted shared evidence")
		}
	}
}

func TestArticlePreparationBatchJudgeKeepsExcerptFallbackSources(t *testing.T) {
	for _, scenario := range []string{"policy disabled", "host blocked", "fetch failed"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			db, p := setup(t)
			_, first := missingArticleStory(t, db, "fallback-first")
			topics, err := db.Topics(ctx)
			if err != nil {
				t.Fatal(err)
			}
			second := source("fallback-second", "Researchers measure robot navigation limits")
			connector := acquireScopedReport(t, db, "", "fallback-second", topics[0], second)
			connector.FullerEvidence = &domain.FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{"example.com"}, PermissionNote: "Fictional permission"}
			if scenario == "policy disabled" {
				connector.FullerEvidence.Enabled = false
			} else if scenario == "host blocked" {
				connector.FullerEvidence.AllowedHosts = []string{"another.example"}
			}
			connector, err = db.SaveSource(ctx, connector, connector.Version, now)
			if err != nil {
				t.Fatal(err)
			}
			if scenario == "fetch failed" {
				second.FullerEvidence = &domain.FullerEvidence{Status: "fetch_failed", FailureCode: "http_503", SourceID: connector.ID, SourceVersion: connector.Version, PolicySHA256: connector.FullerEvidencePolicyHash(), CheckedAt: now}
				connections, _ := db.Connections(ctx)
				if _, err = db.ImportSource(ctx, connector, connections, []domain.Article{second}, 0, now); err != nil {
					t.Fatal(err)
				}
			}
			p.Text = &explanationProbe{}
			calls := attachJudge(t, db, p, func(string) string {
				return `{"fit":true,"weight":"segment","kind":"research","reason":"Supported fictional excerpt."}`
			})
			pool, err := p.ListeningPool(ctx, "", false, now)
			if err != nil || len(pool) != 2 {
				t.Fatal(pool, err)
			}
			for _, candidate := range pool {
				if candidate.Title == first.Title {
					if _, err = p.PrepareListening(ctx, candidate.CoverageID, "", false); err != nil {
						t.Fatal(err)
					}
				}
			}
			if len(*calls) != 2 {
				t.Fatal("excerpt fallback was incorrectly treated as pending permitted acquisition", len(*calls))
			}
		})
	}
}

type capturedFrameProvider struct {
	storylineWriter
	decision       json.RawMessage
	reviewEvidence string
}

type frameBudgetProbe struct {
	storylineWriter
	requests []providers.JSONRequest
}

func (p *frameBudgetProbe) GenerateJSON(ctx context.Context, request providers.JSONRequest) (json.RawMessage, error) {
	p.requests = append(p.requests, request)
	return p.storylineWriter.GenerateJSON(ctx, request)
}

func TestArticlePreparationGroupedWriterBoundsFrozenTargetAndHistory(t *testing.T) {
	ctx := context.Background()
	db, p := setup(t)
	connector, report := missingArticleStory(t, db, "grouped-budget")
	p.Articles = preparationPublisher(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<article>"+strings.Repeat(richExplanationEvidence, 6)+"</article>")
	})
	stories, err := db.Stories(ctx)
	if err != nil || len(stories) != 1 {
		t.Fatal(stories, err)
	}
	requests, err := db.FullerEvidenceCandidates(ctx, p.SnapshotChannel(), stories[0], now)
	if err != nil || !p.Articles.CaptureMissing(ctx, requests, db.SaveFullerEvidence) {
		t.Fatal("grouped fixture did not capture a permitted article", err)
	}
	saved, err := db.Report(ctx, domain.Hash(report.URL))
	if err != nil || saved.Report.FullerEvidence == nil || utf8.RuneCountInString(saved.Report.FullerEvidence.Text) != domain.FullerEvidenceTextLimit {
		t.Fatal("fixture did not reach full article bound", err)
	}
	report = saved.Report
	connections, _ := db.Connections(ctx)
	station := p.SnapshotChannel()
	var target domain.FrameTarget
	for i := range 7 {
		text := fmt.Sprintf("Fictional development %d. ", i) + strings.Repeat("Attributed results with limitations. ", 150)
		report.Excerpt = text[:4000]
		report.PublishedAt = now.Add(-time.Hour + time.Duration(i)*time.Minute)
		if _, err = db.ImportSource(ctx, connector, connections, []domain.Article{report}, 0, now); err != nil {
			t.Fatal(err)
		}
		target = approvedFixtureFrame(t, db, station, "grouped-budget", i > 0, report.PublishedAt, report.URL)
	}
	before, err := db.FrameTargetHistory(ctx, station.ID, target.Frame.ID)
	if err != nil || len(before) != 7 {
		t.Fatal("fixture did not preserve six historical targets", len(before), err)
	}
	probe := &frameBudgetProbe{}
	p.Text = probe
	prepared, err := p.PrepareListening(ctx, target.Coverage.ID(), "alice", false)
	if err != nil || len(probe.requests) != 2 {
		t.Fatal("bounded grouped writing/review failed", err, len(probe.requests))
	}
	var input struct {
		Target  domain.FrameTarget   `json:"target"`
		History []domain.FrameTarget `json:"history"`
	}
	raw, _ := json.Marshal(probe.requests[0].Input)
	if err = json.Unmarshal(raw, &input); err != nil || len(input.History) != 6 {
		t.Fatal("prompt budget dropped exact history targets", len(input.History), err)
	}
	chars := 0
	for _, snapshot := range append([]domain.FrameTarget{input.Target}, input.History...) {
		for _, source := range snapshot.Story.Sources {
			chars += utf8.RuneCountInString(source.Excerpt) + utf8.RuneCountInString(source.FullerEvidence.Text)
			if len(source.Excerpt) != 4000 || source.FullerEvidence.Text == "" {
				t.Fatal("grouped prompt lost complete excerpt or acquired detail")
			}
		}
	}
	if chars > editorial.WritingEvidenceCharacters {
		t.Fatal("grouped writer bypassed aggregate article budget", chars)
	}
	review := probe.requests[1].Input.(map[string]any)["brief"]
	reviewRaw, _ := json.Marshal(review)
	var reviewInput struct {
		Target  domain.FrameTarget   `json:"target"`
		History []domain.FrameTarget `json:"history"`
	}
	if json.Unmarshal(reviewRaw, &reviewInput) != nil || domain.JSONHash(reviewInput.Target) != domain.JSONHash(input.Target) || domain.JSONHash(reviewInput.History) != domain.JSONHash(input.History) {
		t.Fatal("grouped reviewer received different evidence")
	}
	after, err := db.FrameTargetHistory(ctx, station.ID, target.Frame.ID)
	if err != nil || domain.JSONHash(before) != domain.JSONHash(after) || utf8.RuneCountInString(prepared.Segment.Sources[0].FullerEvidence.Text) != domain.FullerEvidenceTextLimit {
		t.Fatal("prompt projection changed approved or published full evidence", err)
	}
	t.Logf("grouped article text: original %d characters, writer/reviewer %d each", 7*(4000+domain.FullerEvidenceTextLimit), chars)
}

func (p *capturedFrameProvider) GenerateJSON(ctx context.Context, request providers.JSONRequest) (json.RawMessage, error) {
	switch request.Task {
	case "story_frame":
		return p.decision, nil
	case "story_frame_review":
		raw, err := json.Marshal(request.Input)
		p.reviewEvidence = string(raw)
		return json.RawMessage(`{"approved":true,"issues":[]}`), err
	default:
		return p.storylineWriter.GenerateJSON(ctx, request)
	}
}

func TestArticlePreparationCapturesBeforeFirstStorylineApproval(t *testing.T) {
	ctx := context.Background()
	db, p := setup(t)
	_, _ = missingArticleStory(t, db, "frame-article")
	pool, err := p.ListeningPool(ctx, "", false, now)
	if err != nil || len(pool) != 1 {
		t.Fatal(pool, err)
	}
	anchor := pool[0].Story
	decision, _ := json.Marshal(map[string]any{"group": true, "frame_id": "", "question": "What does this fictional model evaluation establish?", "title": "Fictional evaluation limits", "promised_points": []string{"Attributed evaluation and response"}, "orientation_points": []string{"The model's measured limits"}, "material": false, "members": []map[string]any{{"story_id": anchor.ID, "relationship": "explicit ongoing evaluation question", "report_ids": []string{anchor.Sources[0].ID}}}})
	writer := &capturedFrameProvider{decision: decision}
	p.Text = writer
	var calls atomic.Int32
	p.Articles = preparationPublisher(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<article>"+richExplanationEvidence+"</article>")
	})
	version := p.SnapshotChannel().SettingsVersion
	if _, err = p.PrepareListeningAtVersion(ctx, pool[0].CoverageID, "", false, version); !errors.Is(err, editorial.ErrListeningSelectionChanged) {
		t.Fatal("first grouping did not request the approved target selection", err)
	}
	targets, err := db.FrameTargets(ctx, p.SnapshotChannel().ID)
	if err != nil || len(targets) != 1 || calls.Load() != 1 || targets[0].Story.Sources[0].FullerEvidence == nil || !strings.Contains(writer.reviewEvidence, "html-main-v1") {
		t.Fatal("frame review/approval froze excerpt-only reporting", targets, calls.Load(), err, writer.reviewEvidence)
	}
	current, _ := db.Story(ctx, anchor.ID)
	if targets[0].Frame.Members[0].EvidenceRevision != current.Version || current.Development() != anchor.Development() {
		t.Fatal("frame did not pin the acquired evidence revision", targets[0].Frame.Members, current)
	}
	pool, err = p.ListeningPool(ctx, "", false, now)
	if err != nil || len(pool) != 1 || pool[0].Origin != domain.OriginFrame {
		t.Fatal("approved grouped candidate unavailable", pool, err)
	}
	prepared, err := p.PrepareListeningAtVersion(ctx, pool[0].CoverageID, "", false, version)
	if err != nil || prepared.Segment.Sources[0].FullerEvidence == nil || calls.Load() != 1 {
		t.Fatal("grouped writing lost frozen full article or refetched it", prepared, calls.Load(), err)
	}
}
