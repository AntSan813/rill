package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/acquisition"
	"github.com/AntSan813/rill/internal/api"
	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

type operatorLogs struct {
	sync.Mutex
	bytes.Buffer
}

func (b *operatorLogs) Write(data []byte) (int, error) {
	b.Lock()
	defer b.Unlock()
	return b.Buffer.Write(data)
}
func (b *operatorLogs) contents() string { b.Lock(); defer b.Unlock(); return b.Buffer.String() }

func operatorClient(t *testing.T, handler http.Handler) *http.Client {
	t.Helper()
	dir, err := os.MkdirTemp(".", ".operator-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	dir, err = filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "operator.sock")
	listener, err := auth.ListenOperator(path, os.Getgid())
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: handler, ConnContext: auth.OperatorConnContext}
	go server.Serve(listener)
	t.Cleanup(func() { server.Close() })
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", path)
	}}
	t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport, Timeout: 10 * time.Second}
}

func operatorFixture(t *testing.T) (*api.Server, *http.Client, *operatorLogs) {
	t.Helper()
	s, _ := setup(t, providers.DisabledSpeech{})
	stationCatalog(t, s)
	var err error
	s.Auth, err = auth.New(s.Store, secureOrigin)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Auth.Close)
	s.Production = &usage.Gate{Repository: s.Store, RequireAccount: true}
	attachModelRuntime(t, s, providers.Config{TextProvider: "preview", SpeechProvider: "none"}, nil)
	logs := &operatorLogs{}
	s.Logger = slog.New(slog.NewJSONHandler(logs, nil))
	return s, operatorClient(t, s.Handler()), logs
}

func operatorRequest(t *testing.T, client *http.Client, method, path string, body any, status int) *httptest.ResponseRecorder {
	t.Helper()
	var data []byte
	if body != nil {
		var err error
		data, err = json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
	}
	r, err := http.NewRequest(method, "http://operator"+path, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Content-Type", "application/json")
	// The socket credential takes precedence over all browser identity inputs.
	r.Header.Set("Origin", "https://untrusted.invalid")
	r.Header.Set("Authorization", "Bearer not-an-operator-credential")
	r.Header.Set("X-FinalFM-Listener", "another-person")
	r.AddCookie(&http.Cookie{Name: auth.CookieName, Value: "invalid"})
	response, err := client.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	result := httptest.NewRecorder()
	for key, values := range response.Header {
		result.Header()[key] = values
	}
	result.WriteHeader(response.StatusCode)
	if _, err := io.Copy(result.Body, response.Body); err != nil {
		t.Fatal(err)
	}
	if result.Code != status {
		t.Fatalf("operator %s %s: %d, want %d: %s", method, path, result.Code, status, result.Body.String())
	}
	return result
}

func TestOperatorAllowedReadsAndEveryRequestPeerAudit(t *testing.T) {
	s, client, logs := operatorFixture(t)
	paths := []string{"/v1/channels", "/v1/channels/ai-tech", "/v1/channels/ai-tech/options", "/v1/channels/ai-tech/curation-preview", "/v1/channels/ai-tech/production", "/v1/voices", "/v1/sources", "/v1/sources/options", "/v1/topics", "/v1/admin/settings/fuller-evidence", "/v1/admin/settings/fuller-evidence/revisions", "/v1/admin/settings/models", "/v1/settings/pricing", "/v1/usage", "/v1/admin/production", "/v1/admin/pipeline", "/v1/admin/pipeline/flow", "/v1/admin/insights"}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) { operatorRequest(t, client, "GET", path, nil, 200) })
	}
	operatorRequest(t, client, "HEAD", "/v1/channels", nil, 200)
	operatorRequest(t, client, "GET", "/v1/admin/fetches/1", nil, 404)
	operatorRequest(t, client, "GET", "/v1/admin/reports/missing", nil, 404)
	operatorRequest(t, client, "GET", "/v1/admin/not-listed", nil, 404)
	entries := strings.Split(strings.TrimSpace(logs.contents()), "\n")
	if len(entries) != len(paths)+4 {
		t.Fatalf("missing peer audits: %d", len(entries))
	}
	for _, entry := range entries {
		var log map[string]any
		if err := json.Unmarshal([]byte(entry), &log); err != nil {
			t.Fatal(err)
		}
		if log["actor_id"] != auth.OperatorID || log["role"] != "operator" || log["peer_uid"] != float64(os.Getuid()) || log["peer_gid"] != float64(os.Getgid()) || log["peer_pid"] != float64(os.Getpid()) || log["event"] != "http_request" || log["level"] == "DEBUG" {
			t.Fatalf("missing operator peer audit fields: %v", log)
		}
	}
	tcp := httptest.NewServer(s.Handler())
	defer tcp.Close()
	r, _ := http.NewRequest("GET", tcp.URL+"/v1/admin/pipeline", nil)
	r.Header.Set("X-FinalFM-Admin", "true")
	r.Header.Set("X-FinalFM-Listener", auth.OperatorID)
	r.Header.Set("X-Operator-UID", "0")
	r.AddCookie(&http.Cookie{Name: auth.CookieName, Value: auth.OperatorID})
	response, err := tcp.Client().Do(r)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 401 {
		t.Fatal("TCP accepted operator spoof", response.StatusCode)
	}
}

func TestOperatorPersonalSessionRoutesRemainDenied(t *testing.T) {
	_, client, _ := operatorFixture(t)
	cases := []struct{ method, path string }{
		{"GET", "/v1/auth/session"}, {"POST", "/v1/auth/exchange"}, {"POST", "/v1/auth/logout"},
		{"POST", "/v1/auth/sign-in"}, {"POST", "/v1/auth/password/forgot"}, {"POST", "/v1/auth/password/reset"}, {"POST", "/v1/auth/invitations/accept"},
		{"GET", "/v1/me/production-budget"}, {"PATCH", "/v1/me/production-budget"},
	}
	for _, id := range []string{"person", auth.OperatorID} {
		for _, route := range []struct{ method, path string }{
			{"GET", "/preferences"}, {"PATCH", "/preferences"}, {"GET", "/ad-policy"},
			{"GET", "/history"}, {"GET", "/completions"}, {"POST", "/completed"},
			{"POST", "/sessions/session"}, {"GET", "/insights"}, {"GET", "/onboarding"}, {"POST", "/onboarding/listening"},
			{"GET", "/stations/ai-tech/selection"}, {"POST", "/stations/ai-tech/prepare"},
		} {
			cases = append(cases, struct{ method, path string }{route.method, "/v1/listeners/" + id + route.path})
		}
	}
	for _, check := range cases {
		t.Run(check.method+check.path, func(t *testing.T) {
			response := operatorRequest(t, client, check.method, check.path, map[string]any{}, 403)
			if !strings.Contains(response.Body.String(), "operator_personal_route_denied") {
				t.Fatal("not a clear personal-session refusal", response.Body.String())
			}
		})
	}
}

func TestOperatorCatalogMutationsAndSettingsActors(t *testing.T) {
	s, client, _ := operatorFixture(t)
	ctx := context.Background()
	var source domain.Source
	response := operatorRequest(t, client, "POST", "/v1/sources", domain.Source{Name: "Politics wire", URL: "https://politics.example/rss", Kind: "rss", Access: "public", Enabled: true, OwnerID: "forged-owner", FullerEvidence: &domain.FullerEvidencePolicy{Enabled: true}}, 200)
	json.Unmarshal(response.Body.Bytes(), &source)
	stored, err := s.Store.Source(ctx, source.ID)
	if err != nil || stored.OwnerID != "" || stored.FullerEvidence == nil || !stored.FullerEvidence.Enabled {
		t.Fatal("operator source was not catalog-owned", stored, err)
	}
	source.Name, source.OwnerID = "Politics revised", "forged-owner"
	operatorRequest(t, client, "PATCH", "/v1/sources/"+source.ID, source, 200)
	stored, _ = s.Store.Source(ctx, source.ID)
	operatorRequest(t, client, "PATCH", "/v1/admin/sources/"+source.ID, stored, 200)
	operatorRequest(t, client, "POST", "/v1/admin/sources", domain.Source{Name: "Second wire", URL: "https://second.example/rss", Kind: "rss", Access: "public", Enabled: true}, 200)
	var topic domain.Topic
	response = operatorRequest(t, client, "POST", "/v1/admin/topics", domain.Topic{Name: "Politics", Keywords: []string{"politics"}, Enabled: true}, 200)
	json.Unmarshal(response.Body.Bytes(), &topic)
	topic.Description = "Government reporting"
	operatorRequest(t, client, "PATCH", "/v1/admin/topics/"+topic.ID, topic, 200)
	operatorRequest(t, client, "PUT", "/v1/admin/topics/"+topic.ID+"/sources/"+source.ID, map[string]any{"version": 0, "interval_minutes": 15, "enabled": true}, 200)
	operatorRequest(t, client, "PUT", "/v1/sources/"+source.ID+"/topics/"+topic.ID, map[string]any{"version": 1, "interval_minutes": 30, "enabled": true}, 200)
	operatorRequest(t, client, "PUT", "/v1/admin/settings/fuller-evidence", map[string]any{"revision": 1, "permission_note": "Permitted public feed evidence"}, 200)
	revisions, err := s.Store.FullerEvidenceSettingsRevisions(ctx)
	if err != nil || len(revisions) != 1 || revisions[0].ActorID != auth.OperatorID {
		t.Fatal("fuller-evidence actor missing", revisions, err)
	}
	operatorRequest(t, client, "POST", "/v1/admin/full-article-defaults", map[string]any{"url": stored.URL, "source_id": source.ID}, 200)
	operatorRequest(t, client, "POST", "/v1/admin/sources/full-articles", map[string]any{}, 200)
	models := decodeModels(t, operatorRequest(t, client, "GET", modelSettingsPath, nil, 200))
	operatorRequest(t, client, "PUT", modelSettingsPath, map[string]any{"revision": models.Settings.Revision, "text": models.Settings.Text, "speech": models.Settings.Speech, "roles": map[string]any{"writer": map[string]any{"additional_instructions": "Explain facts clearly."}}}, 200)
	audits, err := s.Store.SystemSettingsRevisions(ctx, store.ProductionModelsSetting, 50)
	if err != nil || len(audits) != 1 || audits[0].ActorID != auth.OperatorID {
		t.Fatal("model/instruction actor missing", audits, err)
	}
	pricing, _ := s.Store.PricingSettings(ctx)
	model := providers.DecisionModels()[0]
	operatorRequest(t, client, "PATCH", "/v1/settings/pricing", map[string]any{"version": pricing.Version, "rates": []any{map[string]any{"provider": model.Name, "model": model.Model, "namespace": model.Namespace, "input_per_million": 1, "output_per_million": 2, "cached_input_per_million": 0}}}, 200)
	policy, _ := s.Store.ProductionPolicy(ctx)
	budget := usage.MicroUSD(1000000)
	limits := usage.ProductionLimits{PeriodStart: now.Add(-time.Hour), PeriodEnd: now.Add(time.Hour), BudgetMicroUSD: &budget, ConcurrentAttempts: 1, ConcurrentJobs: 1, Payers: []usage.PayerAllowance{{PayerID: "platform", BudgetMicroUSD: &budget, ConcurrentAttempts: 1, ConcurrentJobs: 1}}}
	operatorRequest(t, client, "PATCH", "/v1/admin/production", map[string]any{"version": policy.Version, "stopped": true, "limits": limits}, 200)
	policy, _ = s.Store.ProductionPolicy(ctx)
	operatorRequest(t, client, "PATCH", "/v1/channels/ai-tech/production-budget", map[string]any{"version": policy.Version, "budget_microusd": 0}, 200)
	if _, err := s.Store.Account(ctx, auth.OperatorID); err != auth.ErrAccountNotFound {
		t.Fatal("socket authority inserted an account", err)
	}
}

func TestOperatorStoreAuthorityRequiresSocketPeer(t *testing.T) {
	s, _, _ := operatorFixture(t)
	ctx := auth.WithPrincipal(context.Background(), auth.Principal{AccountID: auth.OperatorID, ListenerID: auth.OperatorID, Role: "operator"})
	if _, err := s.Store.SaveFullerEvidenceSettings(ctx, "Must not save", 1, auth.OperatorID, false, now); err == nil {
		t.Fatal("a role without peer credentials bypassed settings authority")
	}
	for _, key := range []string{store.ProductionModelsSetting, store.AdvertisingSetting} {
		if _, err := s.Store.SaveSystemSettings(ctx, key, 1, json.RawMessage(`{"spoof":true}`), auth.OperatorID, false, now); err == nil {
			t.Fatal("a role without peer credentials bypassed settings authority", key)
		}
	}
	if _, err := s.Auth.IssueInvitation(ctx, auth.OperatorID, auth.InvitationRequest{Email: "spoof@example.invalid", DurationDays: 7, ExpiresInHours: 24, Delivery: "copy"}); err != auth.ErrUnauthorized {
		t.Fatal("a role without peer credentials bypassed invitation authority", err)
	}
}

func TestOperatorStationCreationStudioAndRemoval(t *testing.T) {
	s, client, _ := operatorFixture(t)
	sources, _ := s.Store.Sources(context.Background())
	topics, _ := s.Store.Topics(context.Background())
	body := map[string]any{"name": "Politics", "topic_ids": []string{topics[0].ID}, "source_ids": []string{sources[0].ID}}
	response := operatorRequest(t, client, "POST", "/v1/channels", body, 201)
	var channel domain.Channel
	json.Unmarshal(response.Body.Bytes(), &channel)
	channel, _ = s.Store.Channel(context.Background(), channel.ID)
	if channel.OwnerID != "system" || channel.Visibility != "public" || channel.PublicationMode != domain.PublicationAutomatic || channel.SourceMode != domain.SourcesCatalog {
		t.Fatal("operator station is not a public automatic catalog station", channel)
	}
	response = secureRequest(t, s.Handler(), nil, "GET", "/v1/auth/session", nil, 200, nil)
	if strings.Contains(response.Body.String(), "Operator") {
		t.Fatal("TCP exposed the operator principal")
	}
	path := "/v1/channels/" + channel.ID
	operatorRequest(t, client, "PATCH", path, map[string]any{"settings_version": channel.SettingsVersion, "brief": "Politics reporting", "writing_instructions": "Compare evidence", "player_style": domain.PlayerStyleIDs[0], "transition_sound": "chime", "name": "Politics today", "publication_mode": "automatic"}, 200)
	channel, _ = s.Store.Channel(context.Background(), channel.ID)
	hosts := []any{}
	for _, host := range channel.Hosts {
		hosts = append(hosts, map[string]any{"id": host.ID, "voice": host.Voice, "delivery": "Calm", "name": host.Name, "personality": host.Personality, "role": host.Role})
	}
	operatorRequest(t, client, "PATCH", path+"/hosts", map[string]any{"settings_version": channel.SettingsVersion, "hosts": hosts}, 200)
	channel, _ = s.Store.Channel(context.Background(), channel.ID)
	operatorRequest(t, client, "PATCH", path+"/curation", map[string]any{"settings_version": channel.SettingsVersion, "topic_ids": channel.TopicIDs, "source_ids": channel.SourceIDs, "curation": channel.CurationSettings()}, 200)
	channel, _ = s.Store.Channel(context.Background(), channel.ID)
	operatorRequest(t, client, "DELETE", path, map[string]any{"settings_version": channel.SettingsVersion - 1}, 409)
	operatorRequest(t, client, "DELETE", path, map[string]any{"settings_version": channel.SettingsVersion}, 200)
	operatorRequest(t, client, "GET", path, nil, 404)
	response = operatorRequest(t, client, "GET", "/v1/channels", nil, 200)
	if strings.Contains(response.Body.String(), channel.ID) {
		t.Fatal("removed station remains discoverable")
	}
	retained, err := s.Store.Channel(context.Background(), channel.ID)
	if err != nil || retained.DeletedAt == nil || retained.Brief != "Politics reporting" {
		t.Fatal("removal erased the station instead of retaining it", retained, err)
	}
	active, err := s.Store.Channels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, station := range active {
		if station.ID == channel.ID {
			t.Fatal("worker station enumeration retained a removed station")
		}
	}
	operatorRequest(t, client, "DELETE", "/v1/channels/ai-tech", map[string]any{"settings_version": 1}, 409)
}

func TestOperatorUsesAdministratorResourceVisibility(t *testing.T) {
	s, client, _ := operatorFixture(t)
	ctx := context.Background()
	privateSource := saveArticleSource(t, s.Store, "PRIVATE FEED", "private.example", "person", "public", nil)
	collision := saveArticleSource(t, s.Store, "COLLIDING PRIVATE FEED", "collision.example", auth.OperatorID, "public", nil)
	channel := domain.DefaultChannel()
	channel.ID, channel.OwnerID, channel.Name, channel.Visibility = "private-station", "person", "PRIVATE STATION", "private"
	if _, err := s.Store.CreateChannel(ctx, channel); err != nil {
		t.Fatal(err)
	}
	collisionStation := channel
	collisionStation.ID, collisionStation.OwnerID = "collision-station", auth.OperatorID
	if _, err := s.Store.CreateChannel(ctx, collisionStation); err != nil {
		t.Fatal(err)
	}
	community := channel
	community.ID, community.Name, community.Visibility = "community-station", "Community station", "community"
	if _, err := s.Store.CreateChannel(ctx, community); err != nil {
		t.Fatal(err)
	}
	operatorRequest(t, client, "GET", "/v1/channels/community-station", nil, 200)
	for _, id := range []string{channel.ID, collisionStation.ID} {
		for _, suffix := range []string{"", "/options", "/production"} {
			operatorRequest(t, client, "GET", "/v1/channels/"+id+suffix, nil, 404)
		}
		for _, suffix := range []string{"", "/hosts", "/curation", "/production-budget"} {
			operatorRequest(t, client, "PATCH", "/v1/channels/"+id+suffix, map[string]any{}, 404)
		}
		operatorRequest(t, client, "DELETE", "/v1/channels/"+id, map[string]any{}, 404)
	}
	topics, _ := s.Store.Topics(ctx)
	for _, source := range []domain.Source{privateSource, collision} {
		operatorRequest(t, client, "PATCH", "/v1/sources/"+source.ID, source, 404)
		operatorRequest(t, client, "PATCH", "/v1/admin/sources/"+source.ID, source, 404)
		operatorRequest(t, client, "PUT", "/v1/sources/"+source.ID+"/topics/"+topics[0].ID, map[string]any{}, 404)
	}
	for _, path := range []string{"/v1/channels", "/v1/sources", "/v1/sources/options", "/v1/admin/pipeline/flow"} {
		response := operatorRequest(t, client, "GET", path, nil, 200)
		if path == "/v1/channels" && !strings.Contains(response.Body.String(), community.ID) {
			t.Fatal("community station missing from administrator directory")
		}
		for _, secret := range []string{channel.ID, collisionStation.ID, privateSource.Name, privateSource.URL, collision.Name, collision.URL} {
			if strings.Contains(response.Body.String(), secret) {
				t.Fatalf("%s exposed %s", path, secret)
			}
		}
	}
}

func TestOperatorProductionListDoesNotInheritLegacyListenerOwnership(t *testing.T) {
	s, client, _ := operatorFixture(t)
	ctx := context.Background()
	owner, err := s.Auth.CreateAccount(ctx, "legacy-private-owner", "listener", auth.OperatorID)
	if err != nil {
		t.Fatal(err)
	}
	channel := domain.DefaultChannel()
	channel.ID, channel.Name, channel.OwnerID, channel.Visibility = "LEGACY-PRIVATE-STATION", "PRIVATE LEGACY NAME", owner.ListenerID, "private"
	if _, err := s.Store.CreateChannel(ctx, channel); err != nil {
		t.Fatal(err)
	}
	policy := usage.ProductionPolicy{Limits: &usage.ProductionLimits{PeriodStart: now.Add(-time.Hour), PeriodEnd: now.Add(time.Hour), BudgetMicroUSD: testBudget(100000000), ConcurrentAttempts: 1, ConcurrentJobs: 1,
		Payers: []usage.PayerAllowance{{PayerID: owner.AccountID, BudgetMicroUSD: testBudget(100000000), ConcurrentAttempts: 1, ConcurrentJobs: 1}}}}
	if _, err := s.Store.SaveProductionPolicy(ctx, policy, 1); err != nil {
		t.Fatal(err)
	}
	settings, _ := s.Store.PricingSettings(ctx)
	settings.Rates = []usage.Rate{{Provider: "fixture", Model: "fixture-model", Namespace: "fixture", InputPerMillion: "1", Source: "fixture"}}
	if _, err := s.Store.SavePricing(ctx, settings, settings.Version); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.ReserveAttempt(ctx, usage.Operation{StationID: channel.ID, Stage: "dialogue", Provider: "fixture", Model: "fixture-model", Namespace: "fixture", RequestTokens: &usage.Tokens{Input: 100, Output: 300}}, 1, now, true, usage.Running{}); err != nil {
		t.Fatal(err)
	}
	response := operatorRequest(t, client, "GET", "/v1/admin/production", nil, 200)
	content := withoutUsageLimitMetadata(t, response.Body.String())
	if strings.Contains(content, channel.ID) || strings.Contains(content, channel.Name) || !strings.Contains(content, "Other listeners' private stations") {
		t.Fatal("production list inherited a private listener's identity", response.Body.String())
	}
}

func TestOperatorRefreshAndFeedPreviewUseOnlyLocalFixtures(t *testing.T) {
	s, client, _ := operatorFixture(t)
	if _, err := s.Auth.CreateAccount(context.Background(), "refresh-private-owner", "listener", "person"); err != nil {
		t.Fatal(err)
	}
	private := saveArticleSource(t, s.Store, "Owned feed uses admin refresh", "owned.example", "person", "public", nil)
	topics, _ := s.Store.Topics(context.Background())
	if _, err := s.Store.SaveConnection(context.Background(), domain.Connection{SourceID: private.ID, TopicID: topics[0].ID, Enabled: true, IntervalMinutes: 15}, 0, now); err != nil {
		t.Fatal(err)
	}
	var fetched []string
	var mu sync.Mutex
	s.Connectors = acquisition.Registry{"rss": operatorConnector{fetch: func(_ context.Context, source domain.Source, _ time.Time) ([]domain.Article, error) {
		mu.Lock()
		fetched = append(fetched, source.ID)
		mu.Unlock()
		return []domain.Article{{URL: source.URL + "/story", Publisher: source.Name, Title: "Fictional politics report", Excerpt: "A local fixture", PublishedAt: now}}, nil
	}}}
	response := operatorRequest(t, client, "POST", "/v1/sources/refresh", map[string]any{}, 200)
	if !strings.Contains(response.Body.String(), private.URL) {
		t.Fatal("operator refresh lost the administrator's acquisition summary")
	}
	foundPrivate := false
	for _, id := range fetched {
		foundPrivate = foundPrivate || id == private.ID
	}
	if !foundPrivate {
		t.Fatal("operator did not retain administrator refresh behavior")
	}
	if len(fetched) == 0 {
		t.Fatal("refresh did not exercise catalog acquisition")
	}
	runs, err := s.Store.Fetches(context.Background())
	if err != nil || len(runs) == 0 {
		t.Fatal("catalog fetch audit missing", err)
	}
	var catalogRun domain.FetchRun
	for _, run := range runs {
		if run.SourceID == private.ID {
			operatorRequest(t, client, "GET", "/v1/admin/fetches/"+strconv.FormatInt(run.ID, 10), nil, 404)
		} else {
			catalogRun = run
		}
	}
	detail, err := s.Store.Fetch(context.Background(), catalogRun.ID)
	if err != nil || len(detail.Reports) == 0 {
		t.Fatal("catalog report audit missing", err)
	}
	operatorRequest(t, client, "GET", "/v1/admin/fetches/"+strconv.FormatInt(catalogRun.ID, 10), nil, 200)
	operatorRequest(t, client, "GET", "/v1/admin/reports/"+detail.Reports[0].Report.ID, nil, 200)
	s.FeedClient.HTTP = &http.Client{Transport: productionTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/rss+xml"}}, Body: io.NopCloser(strings.NewReader(`<rss version="2.0"><channel><item><title>Fixture</title><link>https://preview.example/article</link><description>Local evidence</description><pubDate>Thu, 01 Oct 2026 10:00:00 +0000</pubDate></item></channel></rss>`))}, nil
	})}
	// A fresh handler still serves the same API; the fixture client replaces all I/O.
	operatorRequest(t, client, "POST", "/v1/admin/feed-preview", map[string]any{"url": "https://preview.example/rss"}, 200)
}

type operatorConnector struct {
	fetch func(context.Context, domain.Source, time.Time) ([]domain.Article, error)
}

func (c operatorConnector) Fetch(ctx context.Context, source domain.Source, at time.Time) (feeds.FetchResult, error) {
	reports, err := c.fetch(ctx, source, at)
	return feeds.FetchResult{Reports: reports}, err
}

func (c operatorConnector) Preview(context.Context, domain.Source, time.Time) ([]feeds.PreviewItem, error) {
	return nil, nil
}
