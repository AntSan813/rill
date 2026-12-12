package api_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

type generationFixture struct {
	secureFixture
	station  domain.Channel
	document domain.StoryDocument
	metadata domain.CreatorToken
	token    string
	calls    *atomic.Int32
	request  domain.CreatorGenerationRequest
}

func generatedDraftFixture(t *testing.T, hook func(*http.Request, int) error, approve bool) generationFixture {
	return generatedDraftFormatFixture(t, hook, approve, "")
}

func generatedDraftFormatFixture(t *testing.T, hook func(*http.Request, int) error, approve bool, format string) generationFixture {
	t.Helper()
	f := invitedFixture(t)
	calls := &atomic.Int32{}
	var document domain.StoryDocument
	var station domain.Channel
	client := &http.Client{Transport: productionTransport(func(request *http.Request) (*http.Response, error) {
		n := int(calls.Add(1))
		if hook != nil {
			if err := hook(request, n); err != nil {
				return nil, err
			}
		}
		var answer any
		if n%2 == 1 {
			selectedFormat := format
			if selectedFormat == "" {
				selectedFormat = domain.FormatDiscussion
			}
			secondHost := station.Hosts[1].ID
			if format == domain.FormatSolo {
				secondHost = station.Hosts[0].ID
			}
			answer = providers.Dialogue{Format: selectedFormat, FormatReason: "The authored document supports a focused explanation of the experiment and its limits.", Turns: []domain.Turn{{HostID: station.Hosts[0].ID, Text: "The authored document describes a limited experiment.", Kind: "fact", SourceIDs: []string{document.ID}}, {HostID: secondHost, Text: "Its limitations remain important.", Kind: "commentary", SourceIDs: []string{document.ID}}}}
		} else {
			answer = map[string]any{"approved": approve, "issues": []string{}}
		}
		content, _ := json.Marshal(answer)
		envelope, _ := json.Marshal(map[string]any{"output": []any{map[string]any{"content": []any{map[string]any{"type": "output_text", "text": string(content)}}}}})
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(envelope))), Request: request}, nil
	})}
	writer, _, err := providers.NewRegistry().Build(providers.Config{TextProvider: "openai", SpeechProvider: "none", OpenAIKey: "fixture-provider-key-never-log", OpenAIBaseURL: "https://generation-fixture.example/v1"}, client)
	if err != nil {
		t.Fatal(err)
	}
	pricing, _ := f.server.Store.PricingSettings(context.Background())
	for _, provider := range []interface{ Info() providers.Info }{writer} {
		info := provider.Info()
		pricing.Rates = append(pricing.Rates, usage.Rate{Provider: info.Name, Model: info.Model, Namespace: info.Namespace, InputPerMillion: "1", OutputPerMillion: "3", Source: "fictional fixture"})
	}
	if _, err := f.server.Store.SavePricing(context.Background(), pricing, pricing.Version); err != nil {
		t.Fatal(err)
	}
	gate := &usage.Gate{Repository: f.server.Store, RequireAccount: true, Now: func() time.Time { return now }}
	if err = providers.ConfigureAdmission(writer, gate); err != nil {
		t.Fatal(err)
	}
	f.server.Producer.Text, f.server.Producer.Admission, f.server.Production = writer, gate, gate
	f.server.Audio.Admission = gate
	limits := &usage.ProductionLimits{PeriodStart: now.Add(-time.Hour), PeriodEnd: now.Add(time.Hour), BudgetMicroUSD: testBudget(12000000), ConcurrentAttempts: 1, ConcurrentJobs: 1, Payers: []usage.PayerAllowance{{PayerID: f.alice.AccountID, BudgetMicroUSD: testBudget(12000000), ConcurrentAttempts: 1, ConcurrentJobs: 1}}}
	if _, err = f.server.Store.SaveProductionPolicy(context.Background(), usage.ProductionPolicy{Limits: limits}, 1); err != nil {
		t.Fatal(err)
	}
	station = originalStation(t, f, "private")
	if format != "" {
		curation := station.CurationSettings()
		curation.AllowedFormats = []string{format}
		saved := secureRequest(t, f.handler, f.aliceCookie, "PATCH", "/v1/channels/"+station.ID+"/curation", map[string]any{"settings_version": station.SettingsVersion, "labels": station.Labels, "curation": curation}, 200, nil)
		if err = json.Unmarshal(saved.Body.Bytes(), &station); err != nil {
			t.Fatal(err)
		}
	}
	issued := secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/channels/"+station.ID+"/creator-tokens", domain.CreatorTokenRequest{Name: "Explicit generation fixture", AllowGeneration: true}, 201, nil)
	var credential struct {
		Credential domain.CreatorToken `json:"credential"`
		Token      string              `json:"token"`
	}
	if err = json.Unmarshal(issued.Body.Bytes(), &credential); err != nil {
		t.Fatal(err)
	}
	document, _ = machineDocument(t, f, station, credential.Token, "generation-evidence", "Exact authored input", "# Authored context\n\nA limited experiment; not independently verified reporting.", "private")
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := f.server.Audio.Wait(ctx); err != nil {
			t.Error("generation failed to drain", err)
		}
	})
	return generationFixture{secureFixture: f, station: station, document: document, metadata: credential.Credential, token: credential.Token, calls: calls, request: domain.CreatorGenerationRequest{RequestID: "generate-exact-once", DocumentID: document.ID, DocumentRevision: 1, SettingsVersion: station.SettingsVersion}}
}

func generationResponse(t *testing.T, w interface{ Bytes() []byte }) domain.CreatorGeneration {
	t.Helper()
	var value domain.CreatorGeneration
	if err := json.Unmarshal(w.Bytes(), &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func waitGeneration(t *testing.T, f generationFixture, id string) domain.CreatorGeneration {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := f.server.Audio.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	value, err := f.server.Store.CreatorGeneration(context.Background(), f.station.ID, id, f.alice.ListenerID, now)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func TestCreatorGenerationExactRetriesFrozenCitationsPrivateDraftAndExplicitPublish(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var captured string
	f := generatedDraftFixture(t, func(request *http.Request, n int) error {
		if n == 1 {
			raw, _ := io.ReadAll(request.Body)
			captured = string(raw)
			close(entered)
			select {
			case <-release:
			case <-request.Context().Done():
				return request.Context().Err()
			}
		}
		return nil
	}, true)
	path := "/v1/channels/" + f.station.ID
	started := machineRequest(t, f.secureFixture, f.token, "POST", path+"/draft-generations", f.request, 202)
	job := generationResponse(t, started.Body)
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("local generated writer not dispatched")
	}
	if started.Header().Get("Cache-Control") != "private, no-store" || job.Status != "running" || f.calls.Load() != 1 {
		t.Fatal("generation admission/response not bounded", job.Status)
	}
	for range 3 {
		again := generationResponse(t, machineRequest(t, f.secureFixture, f.token, "POST", path+"/draft-generations", f.request, 202).Body)
		if again.ID != job.ID {
			t.Fatal("lost-response retry duplicated operation")
		}
	}
	if f.calls.Load() != 1 {
		t.Fatal("active exact retry dispatched paid work again")
	}
	changed := f.request
	changed.DocumentRevision = 2
	machineRequest(t, f.secureFixture, f.token, "POST", path+"/draft-generations", changed, 409)
	updated := f.document.Content
	updated.Markdown = "# Later private context\n\nDifferent saved revision."
	machineRequest(t, f.secureFixture, f.token, "PATCH", path+"/story-documents/"+f.document.ID, store.StoryDocumentSaveRequest{Revision: 1, RequestID: "update-during-job", Content: updated}, 200)
	close(release)
	done := waitGeneration(t, f, job.ID)
	if done.Status != "succeeded" || done.Draft == nil || f.calls.Load() != 2 || done.Draft.Review != "model-reviewed" {
		t.Fatal("writer/review did not create exactly one reviewed draft", done.Error)
	}
	if len(done.Draft.Evidence) != 0 || len(done.Draft.Content.StoryReferences) != 1 || done.Draft.Content.StoryReferences[0].Revision != 1 || !strings.Contains(captured, "limited experiment") || strings.Contains(captured, "Later private context") {
		t.Fatal("authored Markdown was replaced or fabricated as acquired evidence")
	}
	if pubs, err := f.server.Store.StationPublications(context.Background(), f.station.ID); err != nil || len(pubs) != 0 {
		t.Fatal("generation automatically published", err)
	}
	secureRequest(t, f.handler, f.bobCookie, "GET", path+"/drafts/"+done.Draft.ID, nil, 404, nil)
	rows, err := f.server.Store.UsageEvents(context.Background(), now.Add(-time.Hour), f.station.ID)
	if err != nil || len(rows) != 2 {
		t.Fatal("writer/review attempts missing", err)
	}
	for _, row := range rows {
		if row.Admission.PayerID != f.alice.AccountID || row.Admission.State != "settled" || row.StationID != f.station.ID {
			t.Fatal("wrong attempt payer or unbounded work")
		}
	}
	policy, err := f.server.Store.ProductionPolicy(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	policy.Stopped = true
	if _, err = f.server.Store.SaveProductionPolicy(context.Background(), policy, policy.Version); err != nil {
		t.Fatal(err)
	}
	retry := generationResponse(t, machineRequest(t, f.secureFixture, f.token, "POST", path+"/draft-generations", f.request, 202).Body)
	if retry.Status != "succeeded" || retry.Draft.ID != done.Draft.ID || f.calls.Load() != 2 {
		t.Fatal("completed retry under Stop duplicated work")
	}
	pub := machineRequest(t, f.secureFixture, f.token, "POST", path+"/drafts/"+done.Draft.ID+"/publish", store.CreatorPublishRequest{Revision: 1, SettingsVersion: f.station.SettingsVersion, RequestID: "explicit-publication", Audience: "private", ChangeKind: "style"}, 200)
	var publication store.CreatorPublishResult
	if err = json.Unmarshal(pub.Body.Bytes(), &publication); err != nil {
		t.Fatal(err)
	}
	if len(publication.Segment.StoryReferences) != 1 || publication.Segment.StoryReferences[0].Markdown != f.document.Content.Markdown || publication.Segment.Review != "model-reviewed" || publication.Segment.Writer != "openai" || f.calls.Load() != 2 {
		t.Fatal("explicit publication changed frozen context or called a provider")
	}
	machineRequest(t, f.secureFixture, f.token, "GET", path+"/draft-generations", nil, 200)
}

func TestCreatorGenerationDefaultTokenNoPaidPermissionAndOwnerSessionMayReuseDocument(t *testing.T) {
	f := generatedDraftFixture(t, nil, true)
	path := "/v1/channels/" + f.station.ID
	_, ordinary := creatorMachineToken(t, f.secureFixture, f.station)
	denied := machineRequest(t, f.secureFixture, ordinary, "POST", path+"/draft-generations", f.request, 403)
	if !strings.Contains(denied.Body.String(), "generation_permission_required") || f.calls.Load() != 0 {
		t.Fatal("ordinary token silently gained paid authority")
	}
	secureRequest(t, f.handler, f.bobCookie, "POST", path+"/draft-generations", f.request, 404, nil)
	other := originalStation(t, f.secureFixture, "private")
	request := f.request
	request.SettingsVersion = other.SettingsVersion
	// The authenticated owner deliberately reuses their library across stations.
	started := secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/channels/"+other.ID+"/draft-generations", request, 202, nil)
	job := generationResponse(t, started.Body)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := f.server.Audio.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	read := secureRequest(t, f.handler, f.aliceCookie, "GET", "/v1/channels/"+other.ID+"/draft-generations/"+job.ID, nil, 200, nil)
	if generationResponse(t, read.Body).Status != "succeeded" {
		t.Fatal("owner library reuse failed")
	}
	var credential struct {
		Token string `json:"token"`
	}
	issued := secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/channels/"+other.ID+"/creator-tokens", domain.CreatorTokenRequest{Name: "Other station", AllowGeneration: true}, 201, nil)
	if err := json.Unmarshal(issued.Body.Bytes(), &credential); err != nil {
		t.Fatal(err)
	}
	request.RequestID = "cross-station-machine"
	machineRequest(t, f.secureFixture, credential.Token, "POST", "/v1/channels/"+other.ID+"/draft-generations", request, 403)
	machineRequest(t, f.secureFixture, credential.Token, "GET", "/v1/channels/"+other.ID+"/draft-generations/"+job.ID, nil, 403)
	listed := machineRequest(t, f.secureFixture, credential.Token, "GET", "/v1/channels/"+other.ID+"/draft-generations", nil, 200)
	if strings.Contains(listed.Body.String(), job.ID) || f.calls.Load() != 2 {
		t.Fatal("machine accessed other-origin evidence or dispatched it")
	}
}

func TestCreatorGenerationDispatchAndCompletionFence(t *testing.T) {
	for _, test := range []struct {
		name    string
		blockAt int
		mutate  func(*testing.T, generationFixture)
		code    string
		calls   int32
	}{
		{"stop_before_review", 1, func(t *testing.T, f generationFixture) {
			policy, err := f.server.Store.ProductionPolicy(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			policy.Stopped = true
			if _, err = f.server.Store.SaveProductionPolicy(context.Background(), policy, policy.Version); err != nil {
				t.Fatal(err)
			}
		}, "production_stopped", 1},
		{"token_revoked_before_review", 1, func(t *testing.T, f generationFixture) {
			if _, err := f.server.Store.RevokeCreatorToken(context.Background(), f.station.ID, f.metadata.ID, f.alice.AccountID, 1, now); err != nil {
				t.Fatal(err)
			}
		}, "creator_credential_required", 1},
		{"token_revoked_before_save", 2, func(t *testing.T, f generationFixture) {
			if _, err := f.server.Store.RevokeCreatorToken(context.Background(), f.station.ID, f.metadata.ID, f.alice.AccountID, 1, now); err != nil {
				t.Fatal(err)
			}
		}, "creator_credential_required", 2},
		{"settings_replaced_before_review", 1, func(t *testing.T, f generationFixture) {
			secureRequest(t, f.handler, f.aliceCookie, "PATCH", "/v1/channels/"+f.station.ID, map[string]any{"settings_version": f.station.SettingsVersion, "description": "The owner changed this saved brief."}, 200, nil)
		}, "settings_changed", 1},
		{"settings_replaced_before_save", 2, func(t *testing.T, f generationFixture) {
			secureRequest(t, f.handler, f.aliceCookie, "PATCH", "/v1/channels/"+f.station.ID, map[string]any{"settings_version": f.station.SettingsVersion, "description": "A changed saved brief while review runs."}, 200, nil)
		}, "settings_changed", 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			f := generatedDraftFixture(t, func(request *http.Request, n int) error {
				if n == test.blockAt {
					close(entered)
					select {
					case <-release:
					case <-request.Context().Done():
						return request.Context().Err()
					}
				}
				return nil
			}, true)
			started := machineRequest(t, f.secureFixture, f.token, "POST", "/v1/channels/"+f.station.ID+"/draft-generations", f.request, 202)
			job := generationResponse(t, started.Body)
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("local attempt did not enter")
			}
			test.mutate(t, f)
			close(release)
			done := waitGeneration(t, f, job.ID)
			if done.Status != "failed" || done.Draft != nil || done.Error == nil || done.Error.Code != test.code || f.calls.Load() != test.calls {
				t.Fatalf("stale/access/Stop result saved or extra dispatch: status=%s error=%v calls=%d", done.Status, done.Error, f.calls.Load())
			}
			if drafts, err := f.server.Store.CreatorDrafts(context.Background(), f.station.ID, f.alice.ListenerID, false); err != nil || len(drafts) != 0 {
				t.Fatal("stale work created editable content", err)
			}
		})
	}
}

func TestCreatorGenerationReviewRejectionAndShutdownAreTerminalWithoutImplicitRetry(t *testing.T) {
	t.Run("review", func(t *testing.T) {
		f := generatedDraftFixture(t, nil, false)
		path := "/v1/channels/" + f.station.ID + "/draft-generations"
		job := generationResponse(t, machineRequest(t, f.secureFixture, f.token, "POST", path, f.request, 202).Body)
		done := waitGeneration(t, f, job.ID)
		if done.Status != "failed" || done.Draft != nil || done.Error.Code != "generation_review_rejected" {
			t.Fatal("rejected model dialogue became approved editable work", done.Error)
		}
		machineRequest(t, f.secureFixture, f.token, "POST", path, f.request, 202)
		if f.calls.Load() != 4 {
			t.Fatal("terminal failure repeated the one correction and re-review")
		}
	})
	t.Run("shutdown", func(t *testing.T) {
		entered := make(chan struct{})
		f := generatedDraftFixture(t, func(request *http.Request, n int) error {
			close(entered)
			<-request.Context().Done()
			return request.Context().Err()
		}, true)
		lifecycle, stop := context.WithCancel(context.Background())
		defer stop()
		f.server.Audio.Context = lifecycle
		job := generationResponse(t, machineRequest(t, f.secureFixture, f.token, "POST", "/v1/channels/"+f.station.ID+"/draft-generations", f.request, 202).Body)
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			t.Fatal("job never started")
		}
		stop()
		done := waitGeneration(t, f, job.ID)
		if done.Status != "failed" || done.Error.Code != "generation_interrupted" || done.Draft != nil || f.calls.Load() != 1 {
			t.Fatal("shutdown did not drain terminal receipt", done.Error)
		}
		if f.server.Production.Running().Jobs != 0 || f.server.Production.Running().Attempts != 0 {
			t.Fatal("shutdown leaked bounded admission slots")
		}
	})
}

func TestGeneratedSoloDraftPublishesUnchangedFromSuccessfulReceipt(t *testing.T) {
	f := generatedDraftFormatFixture(t, nil, true, domain.FormatSolo)
	path := "/v1/channels/" + f.station.ID
	started := machineRequest(t, f.secureFixture, f.token, "POST", path+"/draft-generations", f.request, 202)
	job := generationResponse(t, started.Body)
	done := waitGeneration(t, f, job.ID)
	if done.Status != "succeeded" || done.Draft == nil || f.calls.Load() != 2 || done.Draft.Review != "model-reviewed" {
		t.Fatal("solo generation did not save an exact successful draft", done.Error)
	}
	for _, turn := range done.Draft.Content.Turns {
		if turn.HostID != f.station.Hosts[0].ID {
			t.Fatal("solo draft names another host")
		}
	}
	read := machineRequest(t, f.secureFixture, f.token, "GET", path+"/drafts/"+done.Draft.ID, nil, 200)
	var saved domain.CreatorDraft
	if err := json.Unmarshal(read.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if domain.JSONHash(saved.Content) != domain.JSONHash(done.Draft.Content) {
		t.Fatal("receipt did not match saved draft")
	}
	published := machineRequest(t, f.secureFixture, f.token, "POST", path+"/drafts/"+saved.ID+"/publish", store.CreatorPublishRequest{Revision: saved.Revision, SettingsVersion: f.station.SettingsVersion, RequestID: "publish-solo-unchanged", Audience: "private", ChangeKind: "style"}, 200)
	var result store.CreatorPublishResult
	if err := json.Unmarshal(published.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if domain.JSONHash(result.Segment.Turns) != domain.JSONHash(saved.Content.Turns) || domain.JSONHash(result.Segment.Hosts) != domain.JSONHash(f.station.Hosts) || result.Segment.Review != "model-reviewed" || f.calls.Load() != 2 {
		t.Fatal("solo publication changed script/cast/review or called a provider")
	}
	if len(result.Segment.StoryReferences) != 1 || result.Segment.StoryReferences[0].Markdown != f.document.Content.Markdown {
		t.Fatal("solo publication lost exact document evidence")
	}
}
