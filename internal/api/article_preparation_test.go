package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
	"github.com/AntSan813/rill/internal/providers"
)

type articleFrameProvider struct {
	t *testing.T
}

type articlePublisherTransport func(*http.Request) (*http.Response, error)

func (transport articlePublisherTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func (articleFrameProvider) Info() providers.Info {
	return providers.Info{Name: "local-article-frame-fixture", Mode: "generated", Model: "fixture"}
}

func (p articleFrameProvider) GenerateJSON(_ context.Context, request providers.JSONRequest) (json.RawMessage, error) {
	if request.Task == "story_frame_review" || request.Task == "editorial_review" {
		raw, _ := json.Marshal(request.Input)
		if !strings.Contains(string(raw), "measured methods and bounded research findings") {
			p.t.Error("review ran without the acquired frame evidence", request.Task)
		}
		return json.RawMessage(`{"approved":true,"issues":[]}`), nil
	}
	raw, _ := json.Marshal(request.Input)
	if request.Task == "story_frame" {
		var input struct {
			Stories []domain.Story `json:"stories"`
		}
		if err := json.Unmarshal(raw, &input); err != nil || len(input.Stories) == 0 {
			return nil, fmt.Errorf("missing local frame evidence")
		}
		story := input.Stories[0]
		return json.Marshal(map[string]any{"group": true, "frame_id": "", "question": "What does the fictional evaluation establish?", "title": "Fictional evaluation limits", "promised_points": []string{"Reported evaluation limits"}, "orientation_points": []string{"The research evaluation"}, "material": false, "members": []map[string]any{{"story_id": story.ID, "relationship": "an explicit ongoing evaluation question", "report_ids": []string{story.Sources[0].ID}}}})
	}
	if request.Task == "dialogue" {
		var input struct {
			Channel domain.Channel     `json:"channel"`
			Target  domain.FrameTarget `json:"target"`
		}
		if err := json.Unmarshal(raw, &input); err != nil || len(input.Target.Story.Sources) != 1 || input.Target.Story.Sources[0].FullerEvidence == nil {
			return nil, fmt.Errorf("missing captured frame writing evidence")
		}
		return json.Marshal(providers.Dialogue{Format: domain.FormatDiscussion, Turns: []domain.Turn{
			{HostID: input.Channel.Hosts[0].ID, Kind: "fact", Text: input.Target.Story.Title, SourceIDs: []string{input.Target.Story.Sources[0].ID}},
			{HostID: input.Channel.Hosts[1].ID, Kind: "commentary", Text: "Fictional local transport check.", SourceIDs: []string{}},
		}})
	}
	return nil, fmt.Errorf("unexpected local fixture task %s", request.Task)
}

func TestFiniteArticlePreparationCapturesBeforeAutomaticGrouping(t *testing.T) {
	s, h := setup(t, testSpeech{})
	f, _, _ := finitePreparationFixture(t, s, 10)
	f.finishReview()
	f.finishSpeech()
	importFinitePreparationReport(t, s)
	sources, _ := s.Store.Sources(context.Background())
	for _, source := range sources {
		source.FullerEvidence = &domain.FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{"example.com"}, PermissionNote: "Synthetic local article fixture"}
		if _, err := s.Store.SaveSource(context.Background(), source, source.Version, now); err != nil {
			t.Fatal(err)
		}
	}
	var calls atomic.Int32
	publisher := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<article>"+strings.Repeat("Fictional evaluation describes its measured methods and bounded research findings. ", 40)+"</article>")
	}))
	t.Cleanup(publisher.Close)
	local, _ := url.Parse(publisher.URL)
	base := publisher.Client().Transport
	s.Producer.Articles = &feeds.ArticlePreparation{Client: feeds.Client{Now: func() time.Time { return now }, HTTP: &http.Client{Transport: articlePublisherTransport(func(r *http.Request) (*http.Response, error) {
		mapped := r.Clone(r.Context())
		mapped.URL.Scheme, mapped.URL.Host = local.Scheme, local.Host
		response, err := base.RoundTrip(mapped)
		if response != nil {
			response.Request = r
		}
		return response, err
	})}}}
	s.Producer.Text = articleFrameProvider{t: t}
	path := "/v1/listeners/alice/stations/ai-tech"
	selection := readSelection(t, request(t, h, "GET", path+"/selection", nil, 200).Body.Bytes())
	if selection.Selected == nil || calls.Load() != 0 {
		t.Fatal("selection fetched an article", selection, calls.Load())
	}
	request(t, h, "POST", path+"/prepare", map[string]any{"expected_coverage_id": selection.Selected.CoverageID}, 409)
	targets, err := s.Store.FrameTargets(context.Background(), "ai-tech")
	if err != nil || len(targets) != 1 || targets[0].Story.Sources[0].FullerEvidence == nil || calls.Load() != 1 {
		t.Fatal("real preparation path froze excerpt-only evidence", targets, calls.Load(), err)
	}
	selection = readSelection(t, request(t, h, "GET", path+"/selection", nil, 200).Body.Bytes())
	prepared := finitePreparedResult(t, request(t, h, "POST", path+"/prepare", map[string]any{"expected_coverage_id": selection.Selected.CoverageID}, 200))
	if prepared.Segment.Sources[0].FullerEvidence == nil || prepared.Audio == nil || calls.Load() != 1 {
		t.Fatal("grouped preparation did not reuse its frozen article", prepared, calls.Load())
	}
}
