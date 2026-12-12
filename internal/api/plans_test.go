package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/acquisition"
	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/feeds"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/store"
)

func planAccount(t *testing.T, f secureFixture, suffix string, tier plans.Tier) (auth.Account, *http.Cookie) {
	t.Helper()
	value := auth.Account{Principal: auth.Principal{AccountID: "plan-account-" + suffix, ListenerID: "plan-listener-" + suffix, Role: "listener", Handle: "plan-" + suffix}, CreatedAt: now, Active: true, BaseTier: tier}
	if err := f.server.Store.CreateAccount(context.Background(), value); err != nil {
		t.Fatal(err)
	}
	return value, loginCookie(t, f.server, f.handler, value)
}

func savedPlanStation(t *testing.T, f secureFixture, owner auth.Account) (domain.Channel, domain.CreatorDraft, store.CreatorPublishResult) {
	t.Helper()
	ctx := context.Background()
	channel := domain.DefaultChannel()
	channel.ID, channel.OwnerID, channel.Visibility = "saved-"+owner.AccountID, owner.ListenerID, "private"
	channel.PublicationMode, channel.SourceMode = domain.PublicationManual, domain.SourcesOriginalOnly
	channel.SourceIDs, channel.TopicIDs = []string{}, []string{}
	channel.CreatedAt, channel.UpdatedAt = now, now
	channel, err := f.server.Store.CreateChannel(ctx, channel)
	if err != nil {
		t.Fatal(err)
	}
	draft, err := f.server.Store.CreateCreatorDraft(ctx, domain.CreatorDraft{ID: "saved-draft-" + owner.AccountID, StationID: channel.ID, Content: originalScript("Saved private creator work")}, owner.ListenerID, false, now)
	if err != nil {
		t.Fatal(err)
	}
	publication, err := f.server.Store.PublishCreatorDraft(ctx, channel.ID, draft.ID, owner.ListenerID, owner.Handle, false, store.CreatorPublishRequest{Revision: draft.Revision, SettingsVersion: channel.SettingsVersion, RequestID: "saved-publication", ChangeKind: "style"}, now)
	if err != nil {
		t.Fatal(err)
	}
	return channel, draft, publication
}

func requirePlanResponse(t *testing.T, body []byte, capability plans.Capability) {
	t.Helper()
	var value struct {
		Error        string           `json:"error"`
		Capability   plans.Capability `json:"capability"`
		RequiredTier plans.Tier       `json:"required_tier"`
		Message      string           `json:"message"`
	}
	if err := json.Unmarshal(body, &value); err != nil || value.Error != "plan_required" || value.Capability != capability || value.RequiredTier != plans.Creator || value.Message == "" {
		t.Fatalf("nonactionable plan denial: %s %v", body, err)
	}
}

func TestFreePlanReadsPrivateWorkAndCachedAudioButDeniesNewOwnerWork(t *testing.T) {
	f := invitedFixture(t)
	owner, cookie := planAccount(t, f, "free", plans.Free)
	station, draft, published := savedPlanStation(t, f, owner)
	path := "/v1/channels/" + station.ID
	speech := &segueSpeech{}
	f.server.Audio.Speech = speech
	if _, err := f.server.Audio.RenderSegment(context.Background(), published.Segment, published.Segment.Hosts); err != nil {
		t.Fatal(err)
	}
	before := speech.calls.Load()
	audioPath := "/v1/segments/" + published.Segment.ID + "/audio"
	for _, route := range []string{path, path + "/drafts", path + "/drafts/" + draft.ID, path + "/publications", path + "/publications/" + published.Publication.ID, "/v1/stories/" + published.Segment.StoryID, "/v1/segments/" + published.Segment.ID, audioPath} {
		secureRequest(t, f.handler, cookie, "GET", route, nil, 200, nil)
		secureRequest(t, f.handler, f.bobCookie, "GET", route, nil, 404, map[string]string{"X-FinalFM-Listener": owner.ListenerID, "X-FinalFM-Admin": "true"})
	}
	secureRequest(t, f.handler, cookie, "POST", audioPath, map[string]any{}, 200, nil)
	// A second saved publication has no recording. Reading its exact script
	// remains allowed; attempting missing speech is new owner production.
	unvoicedDraft, err := f.server.Store.CreateCreatorDraft(context.Background(), domain.CreatorDraft{ID: "unvoiced-plan-draft", StationID: station.ID, Content: originalScript("Saved transcript without speech")}, owner.ListenerID, false, now)
	if err != nil {
		t.Fatal(err)
	}
	unvoiced, err := f.server.Store.PublishCreatorDraft(context.Background(), station.ID, unvoicedDraft.ID, owner.ListenerID, owner.Handle, false, store.CreatorPublishRequest{Revision: unvoicedDraft.Revision, SettingsVersion: station.SettingsVersion, RequestID: "saved-unvoiced-publication", ChangeKind: "style"}, now)
	if err != nil {
		t.Fatal(err)
	}
	unvoicedAudio := "/v1/segments/" + unvoiced.Segment.ID + "/audio"
	secureRequest(t, f.handler, cookie, "GET", "/v1/segments/"+unvoiced.Segment.ID, nil, 200, nil)
	unvoicedResponse := secureRequest(t, f.handler, cookie, "POST", unvoicedAudio, map[string]any{}, 403, nil)
	requirePlanResponse(t, unvoicedResponse.Body.Bytes(), plans.NewProduction)
	options := editorial.ListeningOptions{PassedCoverageIDs: []string{published.Publication.Coverage().ID()}}
	selectionPath := "/v1/listeners/" + owner.ListenerID + "/stations/" + station.ID
	selection := secureRequest(t, f.handler, cookie, "POST", selectionPath+"/selection", options, 200, nil)
	var projected editorial.ListeningSelection
	if err := json.Unmarshal(selection.Body.Bytes(), &projected); err != nil || projected.Selected == nil || projected.Selected.SegmentID != unvoiced.Segment.ID {
		t.Fatal("missing recording lost readable finite selection", selection.Body.String(), err)
	}
	unvoicedResponse = secureRequest(t, f.handler, cookie, "POST", selectionPath+"/prepare", map[string]any{"expected_coverage_id": projected.Selected.CoverageID, "selection": options}, 403, nil)
	requirePlanResponse(t, unvoicedResponse.Body.Bytes(), plans.NewProduction)
	for _, input := range []struct {
		method, route string
		body          any
		capability    plans.Capability
	}{
		{"POST", "/v1/channels", map[string]any{}, plans.CreateStations},
		{"PATCH", path, map[string]any{}, plans.CreateStations},
		{"PATCH", path + "/curation", map[string]any{}, plans.CreateStations},
		{"POST", path + "/drafts", map[string]any{}, plans.WriteScripts},
		{"PATCH", path + "/drafts/" + draft.ID, map[string]any{}, plans.WriteScripts},
		{"POST", path + "/drafts/" + draft.ID + "/publish", map[string]any{}, plans.PublishScripts},
		{"PATCH", path + "/hosts", map[string]any{}, plans.HostControls},
		{"POST", path + "/voice-auditions", map[string]any{}, plans.HostControls},
		{"GET", path + "/owner-insights", nil, plans.OwnerAnalytics},
		{"POST", "/v1/sources", map[string]any{"name": "Free new feed", "url": "https://feeds.example/free", "kind": "rss", "access": "public", "enabled": true}, plans.CreateSources},
	} {
		w := secureRequest(t, f.handler, cookie, input.method, input.route, input.body, 403, nil)
		requirePlanResponse(t, w.Body.Bytes(), input.capability)
	}
	if speech.calls.Load() != before {
		t.Fatal("read/cache/denied operation requested voice")
	}
	w := secureRequest(t, f.handler, cookie, "GET", "/v1/capabilities", nil, 200, nil)
	var capabilities struct {
		Access plans.Access `json:"access"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &capabilities); err != nil || capabilities.Access.EffectiveTier != plans.Free || !capabilities.Access.Allows(plans.ReadStories) || capabilities.Access.Allows(plans.WriteScripts) {
		t.Fatal("capabilities did not expose authoritative Free access", w.Body.String(), err)
	}
	optionsResponse := secureRequest(t, f.handler, cookie, "GET", path+"/options", nil, 200, nil)
	if !strings.Contains(optionsResponse.Body.String(), `"can_create_sources":false`) {
		t.Fatal("station source options advertise unavailable plan action", optionsResponse.Body.String())
	}
	secureRequest(t, f.handler, cookie, "GET", "/v1/admin/accounts", nil, 403, map[string]string{"X-FinalFM-Admin": "true"})
	// Withdrawal is an owner's availability control, including after expiry.
	secureRequest(t, f.handler, cookie, "POST", path+"/publications/"+published.Publication.ID+"/withdraw", map[string]any{}, 200, nil)
	retained, err := f.server.Store.Publication(context.Background(), station.ID, published.Publication.ID)
	if err != nil || retained.WithdrawnAt.IsZero() || retained.Audience != "private" {
		t.Fatal("withdrawal removed or exposed saved private work", retained, err)
	}
}

func TestCreatorAndStudioAllowDeliveredFeaturesWithoutConferringAdmin(t *testing.T) {
	for _, tier := range []plans.Tier{plans.Creator, plans.Studio} {
		t.Run(string(tier), func(t *testing.T) {
			f := invitedFixture(t)
			account, cookie := planAccount(t, f, string(tier), tier)
			w := secureRequest(t, f.handler, cookie, "POST", "/v1/channels", map[string]any{"name": "Plan fixture", "visibility": "private", "source_mode": "original_only", "source_ids": []string{}, "topic_ids": []string{}}, 201, nil)
			var station domain.Channel
			if err := json.Unmarshal(w.Body.Bytes(), &station); err != nil {
				t.Fatal(err)
			}
			f.alice, f.aliceCookie = account, cookie
			draft := creatorDraftRequest(t, f, station, originalScript("Created with released plan features"))
			creatorPublishRequest(t, f, station, draft, "plan-publication", "style", "private")
			path := "/v1/channels/" + station.ID
			secureRequest(t, f.handler, cookie, "GET", path+"/owner-insights", nil, 200, nil)
			hosts := []map[string]string{}
			for _, host := range station.Hosts {
				hosts = append(hosts, map[string]string{"id": host.ID, "voice": host.Voice, "delivery": host.Delivery})
			}
			secureRequest(t, f.handler, cookie, "PATCH", path+"/hosts", map[string]any{"settings_version": station.SettingsVersion, "hosts": hosts}, 200, nil)
			secureRequest(t, f.handler, cookie, "POST", path+"/voice-auditions", map[string]any{"hosts": hosts[:1]}, 200, nil)
			secureRequest(t, f.handler, cookie, "POST", "/v1/sources", map[string]any{"name": "Plan source", "url": "https://feeds.example/" + string(tier), "kind": "rss", "access": "public", "enabled": true}, 200, nil)
			secureRequest(t, f.handler, cookie, "GET", "/v1/admin/accounts", nil, 403, map[string]string{"X-FinalFM-Admin": "true"})
			capabilities := secureRequest(t, f.handler, cookie, "GET", "/v1/capabilities", nil, 200, nil)
			if !strings.Contains(capabilities.Body.String(), `"effective_tier":"`+string(tier)+`"`) {
				t.Fatal("resolved plan mismatch", capabilities.Body.String())
			}
		})
	}
}

func testPlanGrant(t *testing.T, f secureFixture, owner auth.Account, tier plans.Tier, duration time.Duration) auth.AdminGrant {
	t.Helper()
	admin, err := f.server.Auth.CreateAccount(context.Background(), "plan-grant-admin", "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	grant, err := f.server.Store.ChangeAccountGrant(context.Background(), admin.AccountID, owner.AccountID, "assign", 0, tier, duration, "plan-test-gift", now)
	if err != nil {
		t.Fatal(err)
	}
	return grant
}

func TestGrantExpiryPreservesSessionPrivateDraftAndCachedPlayback(t *testing.T) {
	f := invitedFixture(t)
	owner, cookie := planAccount(t, f, "gift", plans.Free)
	grant := testPlanGrant(t, f, owner, plans.Studio, time.Minute)
	f.alice, f.aliceCookie = owner, cookie
	station := originalStation(t, f, "private")
	draft := creatorDraftRequest(t, f, station, originalScript("Timed creator work"))
	published := creatorPublishRequest(t, f, station, draft, "gift-publication", "style", "private")
	audioPath := "/v1/segments/" + published.Segment.ID + "/audio"
	secureRequest(t, f.handler, cookie, "POST", audioPath, map[string]any{}, 200, nil)
	clock := grant.ExpiresAt
	f.server.Now, f.server.Auth.Now = func() time.Time { return clock }, func() time.Time { return clock }
	w := secureRequest(t, f.handler, cookie, "GET", "/v1/auth/session", nil, 200, nil)
	var session struct {
		Authenticated bool         `json:"authenticated"`
		Access        plans.Access `json:"access"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &session); err != nil || !session.Authenticated || session.Access.EffectiveTier != plans.Free || session.Access.GrantActive {
		t.Fatal("gift expiry removed account/session or retained upgraded access", w.Body.String(), err)
	}
	path := "/v1/channels/" + station.ID
	for _, route := range []string{path, path + "/drafts/" + draft.ID, path + "/publications/" + published.Publication.ID, audioPath} {
		secureRequest(t, f.handler, cookie, "GET", route, nil, 200, nil)
		secureRequest(t, f.handler, f.bobCookie, "GET", route, nil, 404, nil)
	}
	secureRequest(t, f.handler, cookie, "POST", audioPath, map[string]any{}, 200, nil)
	w = secureRequest(t, f.handler, cookie, "POST", path+"/drafts", map[string]any{}, 403, nil)
	requirePlanResponse(t, w.Body.Bytes(), plans.WriteScripts)
	current, err := f.server.Store.Channel(context.Background(), station.ID)
	if err != nil || current.OwnerID != owner.ListenerID || current.Visibility != "private" {
		t.Fatal("expiry deleted, reassigned or exposed an owner's station", current, err)
	}
	production := secureRequest(t, f.handler, cookie, "GET", path+"/production", nil, 200, nil)
	if !strings.Contains(production.Body.String(), `"reason":"plan_required"`) {
		t.Fatal("expired owner work appeared production-ready", production.Body.String())
	}
	selection := secureRequest(t, f.handler, cookie, "GET", "/v1/listeners/"+owner.ListenerID+"/stations/"+station.ID+"/selection", nil, 200, nil)
	if !strings.Contains(selection.Body.String(), `"state":"ready"`) || !strings.Contains(selection.Body.String(), `"audio_ready":true`) {
		t.Fatal("expired grant blocked already cached finite listening", selection.Body.String())
	}
}

type planConnector struct {
	ownerSource  string
	ownerCalls   atomic.Int32
	catalogCalls atomic.Int32
	afterOwner   func()
}

func (connector *planConnector) Fetch(_ context.Context, source domain.Source, at time.Time) (feeds.FetchResult, error) {
	if source.ID != connector.ownerSource {
		connector.catalogCalls.Add(1)
		return feeds.FetchResult{}, nil
	}
	connector.ownerCalls.Add(1)
	if connector.afterOwner != nil {
		connector.afterOwner()
	}
	return feeds.FetchResult{Reports: []domain.Article{{URL: "https://example.com/private-plan-report", Title: "AI researchers publish a documented benchmark evaluation", Publisher: source.Name, Excerpt: "The fictional evaluation explains its controlled measurements and limited dataset.", PublishedAt: at.Add(-time.Minute)}}}, nil
}

func (connector *planConnector) Preview(context.Context, domain.Source, time.Time) ([]feeds.PreviewItem, error) {
	return nil, nil
}

func planSource(t *testing.T, f secureFixture, owner auth.Account) (domain.Source, domain.Connection) {
	t.Helper()
	source, err := f.server.Store.SaveSource(context.Background(), domain.Source{Name: "Plan owner source", Kind: "rss", URL: "https://feeds.example/private-plan", Categories: []string{"Research"}, Access: "public", OwnerID: owner.ListenerID, Enabled: true}, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	topics, err := f.server.Store.Topics(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, topic := range topics {
		if topic.Name == "Research" {
			connection, err := f.server.Store.SaveConnection(context.Background(), domain.Connection{SourceID: source.ID, TopicID: topic.ID, Enabled: true, IntervalMinutes: 15}, 0, now)
			if err != nil {
				t.Fatal(err)
			}
			return source, connection
		}
	}
	t.Fatal("fixture topic missing")
	return domain.Source{}, domain.Connection{}
}

func TestExpiredGrantStopsOwnerAcquisitionAndWorkerWithoutChangingHistory(t *testing.T) {
	f := invitedFixture(t)
	owner, cookie := planAccount(t, f, "worker", plans.Free)
	grant := testPlanGrant(t, f, owner, plans.Creator, time.Minute)
	source, connection := planSource(t, f, owner)
	channel := domain.DefaultChannel()
	channel.ID, channel.OwnerID, channel.Visibility = "plan-worker", owner.ListenerID, "private"
	channel.SourceIDs, channel.TopicIDs = []string{source.ID}, []string{connection.TopicID}
	channel, err := f.server.Store.CreateChannel(context.Background(), channel)
	if err != nil {
		t.Fatal(err)
	}
	writer := &countingWriter{}
	clock := now
	f.server.Now, f.server.Auth.Now = func() time.Time { return clock }, func() time.Time { return clock }
	f.server.Producer = &editorial.Producer{Store: f.server.Store, Channel: channel, Text: writer, Memory: editorial.LocalMemory{Reader: f.server.Store}, Now: f.server.Now}
	connector := &planConnector{ownerSource: source.ID}
	f.server.Connectors = acquisition.Registry{"rss": connector}
	secureRequest(t, f.handler, cookie, "POST", "/v1/channels/"+channel.ID+"/produce", map[string]int{"count": 1}, 422, nil)
	f.server.SyncNews(context.Background())
	if writer.calls.Load() != 0 {
		t.Fatal("worker wrote a private script")
	}
	prepareFixtureScripts(t, f.server, channel.ID, owner.ListenerID, map[string]int{"count": 1})
	secureRequest(t, f.handler, cookie, "POST", "/v1/channels/"+channel.ID+"/produce", map[string]int{"count": 1}, 200, nil)
	first, err := f.server.Store.LatestShow(context.Background(), channel.ID)
	if err != nil || connector.ownerCalls.Load() != 1 || writer.calls.Load() != 1 {
		t.Fatal("active Creator grant did not allow scoped acquisition/production", first, err)
	}
	clock = grant.ExpiresAt.Add(time.Minute)
	f.server.SyncNews(context.Background())
	if _, err := f.server.RefreshSources(context.Background()); err != nil {
		t.Fatal("expired private owner stopped unrelated catalog acquisition", err)
	}
	current, err := f.server.Store.LatestShow(context.Background(), channel.ID)
	if err != nil || current.ID != first.ID || connector.ownerCalls.Load() != 1 || writer.calls.Load() != 1 || connector.catalogCalls.Load() < 2 {
		t.Fatal("expired source/worker continued new owner work or replaced history", current, err)
	}
	if status := f.server.NewsStatus(); status.ProductionBlock != "" || status.Producing {
		t.Fatal("acquisition-only worker attempted production", status)
	}
	secureRequest(t, f.handler, cookie, "GET", "/v1/channels/"+channel.ID+"/show", nil, 200, nil)
	secureRequest(t, f.handler, f.bobCookie, "GET", "/v1/channels/"+channel.ID+"/show", nil, 404, nil)
}

func TestGrantExpiringDuringFetchDiscardsNewPrivateReporting(t *testing.T) {
	f := invitedFixture(t)
	owner, _ := planAccount(t, f, "fetch", plans.Free)
	grant := testPlanGrant(t, f, owner, plans.Studio, time.Minute)
	source, _ := planSource(t, f, owner)
	var clock atomic.Int64
	clock.Store(now.UnixNano())
	f.server.Now = func() time.Time { return time.Unix(0, clock.Load()).UTC() }
	connector := &planConnector{ownerSource: source.ID, afterOwner: func() { clock.Store(grant.ExpiresAt.UnixNano()) }}
	f.server.Connectors = acquisition.Registry{"rss": connector}
	result, err := f.server.RefreshSources(context.Background())
	if err != nil || connector.ownerCalls.Load() != 1 {
		t.Fatal("admitted fixture acquisition failed", result, err)
	}
	blocked := false
	for _, feed := range result.Feeds {
		if feed.Name == source.Name {
			blocked = strings.Contains(feed.Error, "Creator or Studio")
		}
	}
	stories, err := f.server.Store.Stories(context.Background())
	if err != nil || !blocked {
		t.Fatal("fetch result did not record the expiry block", result, err)
	}
	for _, story := range stories {
		if story.AcquisitionScope == owner.ListenerID {
			t.Fatal("expired owner fetch imported new private reporting")
		}
	}
}
