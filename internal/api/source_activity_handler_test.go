package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/acquisition"
	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
	"github.com/AntSan813/rill/internal/plans"
)

type sourceActivityWire struct {
	SourceID string `json:"source_id"`
	Health   struct {
		State       string    `json:"state"`
		LastSuccess time.Time `json:"last_success"`
		Failure     string    `json:"failure"`
	} `json:"health"`
	Items7D  int       `json:"items_7d"`
	LatestAt time.Time `json:"latest_at"`
	Recent   []struct {
		Title       string    `json:"title"`
		URL         string    `json:"url"`
		PublishedAt time.Time `json:"published_at"`
	} `json:"recent"`
}

type forbiddenSourceActivityConnector struct{ t *testing.T }

func (connector forbiddenSourceActivityConnector) Fetch(context.Context, domain.Source, time.Time) (feeds.FetchResult, error) {
	connector.t.Error("source activity attempted an outbound source fetch")
	return feeds.FetchResult{}, errors.New("source activity must read stored data only")
}

func (connector forbiddenSourceActivityConnector) Preview(context.Context, domain.Source, time.Time) ([]feeds.PreviewItem, error) {
	connector.t.Error("source activity attempted an outbound preview")
	return nil, errors.New("source activity must read stored data only")
}

func readSourceActivity(t *testing.T, f secureFixture, cookie *http.Cookie) map[string]sourceActivityWire {
	t.Helper()
	w := secureRequest(t, f.handler, cookie, "GET", "/v1/sources/activity", nil, http.StatusOK, nil)
	if w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal("source activity can be cached outside its account", w.Header())
	}
	var response struct {
		Sources []sourceActivityWire `json:"sources"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	var raw struct {
		Sources []struct {
			Health map[string]json.RawMessage `json:"health"`
		} `json:"sources"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	result := map[string]sourceActivityWire{}
	for i, value := range response.Sources {
		if _, exists := result[value.SourceID]; exists || value.Recent == nil {
			t.Fatal("duplicate source or missing recent array", w.Body.String())
		}
		if _, exists := raw.Sources[i].Health["failure"]; value.Health.Failure == "" && exists {
			t.Fatal("empty or redacted failure must be absent from the wire", w.Body.String())
		}
		result[value.SourceID] = value
	}
	return result
}

func finishSourceActivityFetch(t *testing.T, f secureFixture, source domain.Source, status, failure string) {
	t.Helper()
	ctx := context.Background()
	connections, err := f.server.Store.Connections(ctx)
	if err != nil {
		t.Fatal(err)
	}
	selected := []domain.Connection{}
	for _, connection := range connections {
		if connection.SourceID == source.ID && connection.Enabled {
			selected = append(selected, connection)
		}
	}
	run, err := f.server.Store.BeginFetch(ctx, source, selected, now)
	if err != nil {
		t.Fatal(err)
	}
	run.Status, run.Error = status, failure
	if err := f.server.Store.FinishFetch(ctx, run, selected, now); err != nil {
		t.Fatal(err)
	}
}

func TestSourceActivityRequiresCreatorAccount(t *testing.T) {
	f := invitedFixture(t)
	secureRequest(t, f.handler, nil, "GET", "/v1/sources/activity", nil, http.StatusUnauthorized, nil)
	_, free := planAccount(t, f, "activity-free", plans.Free)
	w := secureRequest(t, f.handler, free, "GET", "/v1/sources/activity", nil, http.StatusForbidden, nil)
	requirePlanResponse(t, w.Body.Bytes(), plans.CreateSources)
}

func TestSourceActivityMatchesOptionsAndKeepsOwnerEvidencePrivate(t *testing.T) {
	f := invitedFixture(t)
	ctx := context.Background()
	_, creator := planAccount(t, f, "activity-creator", plans.Creator)
	_, other := planAccount(t, f, "activity-other", plans.Creator)
	own := ownedSource(t, f, creator, "My private wire", "https://my-private.example/rss")
	foreign := ownedSource(t, f, other, "Other private wire", "https://other-private.example/rss")
	sourceResearchConnection(t, f, creator, own)
	sourceResearchConnection(t, f, other, foreign)
	sources, err := f.server.Store.Sources(ctx)
	if err != nil {
		t.Fatal(err)
	}
	catalog := []domain.Source{}
	for _, source := range sources {
		if source.OwnerID == "" {
			catalog = append(catalog, source)
		}
	}
	if len(catalog) < 2 {
		t.Fatal("fixture requires two catalog sources")
	}
	for i, source := range []domain.Source{catalog[0], own, foreign} {
		// The same canonical URL must retain three separate acquisition bodies.
		article := domain.Article{URL: "https://reports.example/shared-url", Title: []string{"Catalog research result", "OWN-PRIVATE-ITEM", "FOREIGN-PRIVATE-ITEM"}[i], Publisher: source.Name, Excerpt: "A fictional stored source item for account isolation.", PublishedAt: now.Add(-time.Hour)}
		importStationReports(t, f.server, source, []domain.Article{article})
	}
	finishSourceActivityFetch(t, f, catalog[0], "success", "")
	finishSourceActivityFetch(t, f, catalog[1], "error", "CATALOG-PRIVATE-ERROR")
	finishSourceActivityFetch(t, f, own, "error", "OWN-PRIVATE-ERROR")
	finishSourceActivityFetch(t, f, foreign, "error", "FOREIGN-PRIVATE-ERROR")
	f.server.Connectors = acquisition.Registry{"rss": forbiddenSourceActivityConnector{t}, "website": forbiddenSourceActivityConnector{t}}
	values := readSourceActivity(t, f, creator)
	if _, visible := values[foreign.ID]; visible {
		t.Fatal("another owner's source appeared in activity")
	}
	if values[own.ID].Items7D != 1 || len(values[own.ID].Recent) != 1 || values[own.ID].Recent[0].Title != "OWN-PRIVATE-ITEM" || values[own.ID].Health.Failure != "OWN-PRIVATE-ERROR" || values[own.ID].Health.State != "failing" {
		t.Fatalf("own item, acquisition scope or failure was lost: %+v", values[own.ID])
	}
	healthy := values[catalog[0].ID]
	if healthy.Health.State != "healthy" || !healthy.Health.LastSuccess.Equal(now) || healthy.Items7D < 1 {
		t.Fatalf("creator catalog health did not use stored current fetches: %+v", healthy)
	}
	failing := values[catalog[1].ID]
	if failing.Health.State != "failing" || failing.Health.Failure != "" {
		t.Fatalf("catalog failure was exposed or coarse state missing: %+v", failing)
	}
	options := secureRequest(t, f.handler, creator, "GET", "/v1/sources/options", nil, 200, nil)
	var optionWire struct {
		Sources []struct{ ID string } `json:"sources"`
	}
	if err := json.Unmarshal(options.Body.Bytes(), &optionWire); err != nil {
		t.Fatal(err)
	}
	optionIDs, activityIDs := []string{}, []string{}
	for _, source := range optionWire.Sources {
		optionIDs = append(optionIDs, source.ID)
	}
	for id := range values {
		activityIDs = append(activityIDs, id)
	}
	sort.Strings(optionIDs)
	sort.Strings(activityIDs)
	if !reflect.DeepEqual(optionIDs, activityIDs) {
		t.Fatal("activity visibility differs from source options", activityIDs, optionIDs)
	}
	body, _ := json.Marshal(values)
	for _, forbidden := range []string{foreign.ID, foreign.URL, "FOREIGN-PRIVATE-ITEM", "FOREIGN-PRIVATE-ERROR", "CATALOG-PRIVATE-ERROR", catalog[0].URL, catalog[1].URL, `"acquisition_scope"`, `"owner_id"`} {
		if strings.Contains(string(body), forbidden) {
			t.Fatal("activity leaked configuration or foreign acquisition", forbidden, string(body))
		}
	}
	operator := auth.Account{Principal: auth.Principal{AccountID: "activity-admin", ListenerID: "activity-admin-listener", Handle: "activity-admin", Role: "admin"}, Active: true, BaseTier: plans.Free, CreatedAt: now}
	if err := f.server.Store.CreateAccount(ctx, operator); err != nil {
		t.Fatal(err)
	}
	admin := loginCookie(t, f.server, f.handler, operator)
	adminValues := readSourceActivity(t, f, admin)
	if adminValues[catalog[1].ID].Health.Failure != "CATALOG-PRIVATE-ERROR" {
		t.Fatal("operator could not inspect the catalog failure")
	}
	if _, exists := adminValues[own.ID]; exists {
		t.Fatal("operator saw another owner's source")
	}
	if _, exists := adminValues[foreign.ID]; exists {
		t.Fatal("operator saw the second owner's source")
	}
}

func TestSourceActivityIgnoresDisabledTopicsAndStaleConfiguration(t *testing.T) {
	f := invitedFixture(t)
	ctx := context.Background()
	source := ownedSource(t, f, f.aliceCookie, "Versioned activity wire", "https://versioned-activity.example/feed")
	connection := sourceResearchConnection(t, f, f.aliceCookie, source)
	finishSourceActivityFetch(t, f, source, "success", "")
	if value := readSourceActivity(t, f, f.aliceCookie)[source.ID]; value.Health.State != "healthy" {
		t.Fatalf("current configuration not healthy: %+v", value)
	}
	source.URL = "https://versioned-activity.example/replaced-feed"
	secureRequest(t, f.handler, f.aliceCookie, "PATCH", "/v1/sources/"+source.ID, source, 200, nil)
	if value := readSourceActivity(t, f, f.aliceCookie)[source.ID]; value.Health.State != "waiting" || value.Health.LastSuccess.IsZero() {
		t.Fatalf("old fetch established new configuration health or erased history: %+v", value)
	}
	topics, err := f.server.Store.Topics(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, topic := range topics {
		if topic.ID == connection.TopicID {
			topic.Enabled = false
			if _, err := f.server.Store.SaveTopic(ctx, topic, topic.Version, now); err != nil {
				t.Fatal(err)
			}
		}
	}
	if value := readSourceActivity(t, f, f.aliceCookie)[source.ID]; value.Health.State != "needs_topic" || !value.Health.LastSuccess.IsZero() {
		t.Fatalf("a disabled topic counted as an active connection: %+v", value)
	}
}

func TestSourceActivityOperatorMatchesOptionsWithoutLegacyOwnerScope(t *testing.T) {
	s, client, _ := operatorFixture(t)
	foreign := saveArticleSource(t, s.Store, "Foreign source activity", "foreign-activity.example", "another-owner", "public", nil)
	legacy := saveArticleSource(t, s.Store, "Legacy operator collision", "legacy-operator.example", auth.OperatorID, "public", nil)
	for _, source := range []domain.Source{foreign, legacy} {
		importStationReports(t, s, source, []domain.Article{{URL: "https://reports.example/" + source.ID, Title: "PRIVATE ITEM " + source.Name, Publisher: source.Name, Excerpt: "Private acquired evidence must not inherit socket authority.", PublishedAt: now}})
	}
	options := operatorRequest(t, client, "GET", "/v1/sources/options", nil, http.StatusOK)
	activity := operatorRequest(t, client, "GET", "/v1/sources/activity", nil, http.StatusOK)
	var optionWire struct {
		Sources []struct{ ID string } `json:"sources"`
	}
	var activityWire struct {
		Sources []sourceActivityWire `json:"sources"`
	}
	if err := json.Unmarshal(options.Body.Bytes(), &optionWire); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(activity.Body.Bytes(), &activityWire); err != nil {
		t.Fatal(err)
	}
	optionIDs, activityIDs := []string{}, []string{}
	for _, value := range optionWire.Sources {
		optionIDs = append(optionIDs, value.ID)
	}
	for _, value := range activityWire.Sources {
		activityIDs = append(activityIDs, value.SourceID)
	}
	sort.Strings(optionIDs)
	sort.Strings(activityIDs)
	if !reflect.DeepEqual(optionIDs, activityIDs) {
		t.Fatalf("operator activity inherited a private scope outside options: activity=%v options=%v", activityIDs, optionIDs)
	}
	for _, source := range []domain.Source{foreign, legacy} {
		for _, secret := range []string{source.ID, source.Name, source.URL, "PRIVATE ITEM " + source.Name} {
			if strings.Contains(activity.Body.String(), secret) {
				t.Fatalf("operator activity exposed another owner's %q", secret)
			}
		}
	}
}
