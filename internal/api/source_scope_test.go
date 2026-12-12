package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/plans"
)

func ownedSource(t *testing.T, f secureFixture, cookie *http.Cookie, name, url string) domain.Source {
	t.Helper()
	w := secureRequest(t, f.handler, cookie, "POST", "/v1/sources", map[string]any{"name": name, "url": url, "kind": "rss", "categories": []string{"Research"}, "access": "public", "enabled": true, "owner_id": "spoofed-owner"}, 200, nil)
	var wire domain.Source
	if err := json.Unmarshal(w.Body.Bytes(), &wire); err != nil {
		t.Fatal(err)
	}
	value, err := f.server.Store.Source(context.Background(), wire.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(w.Body.String(), `"owner_id"`) || !strings.Contains(w.Body.String(), `"owned":true`) || !strings.Contains(w.Body.String(), `"can_edit":true`) {
		t.Fatal("owned source response lost capabilities or exposed an internal identity", w.Body.String())
	}
	return value
}

func sourceResearchConnection(t *testing.T, f secureFixture, cookie *http.Cookie, source domain.Source) domain.Connection {
	t.Helper()
	topics, err := f.server.Store.Topics(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, topic := range topics {
		if topic.Name == "Research" {
			w := secureRequest(t, f.handler, cookie, "PUT", "/v1/sources/"+source.ID+"/topics/"+topic.ID, map[string]any{"version": 0, "interval_minutes": 15, "enabled": true}, 200, nil)
			var value domain.Connection
			if err := json.Unmarshal(w.Body.Bytes(), &value); err != nil {
				t.Fatal(err)
			}
			return value
		}
	}
	t.Fatal("research topic missing")
	return domain.Connection{}
}

func manualSourceStation(t *testing.T, f secureFixture, cookie *http.Cookie, source domain.Source, connection domain.Connection) domain.Channel {
	t.Helper()
	w := secureRequest(t, f.handler, cookie, "POST", "/v1/channels", map[string]any{"name": "Owned reporting station", "visibility": "community", "publication_mode": "manual", "source_mode": "catalog", "source_ids": []string{source.ID}, "topic_ids": []string{connection.TopicID}}, 201, nil)
	return decodeStation(t, w)
}

func TestOwnedSourceConfigurationAndSelectionRejectForeignIDs(t *testing.T) {
	f := invitedFixture(t)
	a := ownedSource(t, f, f.aliceCookie, "Private Alpha Wire", "https://owned.example/feed.xml")
	b := ownedSource(t, f, f.bobCookie, "Private Alpha Wire", "https://owned.example/feed.xml")
	if a.OwnerID != f.alice.ListenerID || b.OwnerID != f.bob.ListenerID || a.ID == b.ID {
		t.Fatal("creation trusted a supplied owner or collided across owners", a, b)
	}
	connection := sourceResearchConnection(t, f, f.aliceCookie, a)
	for _, path := range []string{"/v1/sources", "/v1/channels/ai-tech/options"} {
		w := secureRequest(t, f.handler, f.bobCookie, "GET", path, nil, 200, nil)
		if strings.Contains(w.Body.String(), a.ID) || strings.Contains(w.Body.String(), connection.SourceID) || strings.Contains(w.Body.String(), "research.example/feed") || !strings.Contains(w.Body.String(), b.ID) {
			t.Fatal("source discovery leaked foreign configuration or hid actor-owned choices", w.Body.String())
		}
	}
	for _, id := range []string{a.ID, "unknown-source"} {
		secureRequest(t, f.handler, f.bobCookie, "PATCH", "/v1/sources/"+id, a, 404, nil)
		secureRequest(t, f.handler, f.bobCookie, "PUT", "/v1/sources/"+id+"/topics/"+connection.TopicID, map[string]any{"version": 1, "interval_minutes": 15, "enabled": true}, 404, nil)
		secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/channels", map[string]any{"name": "Forbidden selection", "visibility": "private", "source_mode": "catalog", "source_ids": []string{id}, "topic_ids": []string{connection.TopicID}}, 400, nil)
	}
	catalog, _ := f.server.Store.Sources(context.Background())
	for _, value := range catalog {
		if value.OwnerID == "" {
			secureRequest(t, f.handler, f.bobCookie, "PATCH", "/v1/sources/"+value.ID, value, 403, nil)
			secureRequest(t, f.handler, f.bobCookie, "PUT", "/v1/sources/"+value.ID+"/topics/"+connection.TopicID, map[string]any{"version": 1, "interval_minutes": 15, "enabled": true}, 403, nil)
			break
		}
	}
	secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/admin/sources", a, 403, nil)
	secureRequest(t, f.handler, f.aliceCookie, "PUT", "/v1/sources/"+a.ID+"/topics/"+connection.TopicID, map[string]any{"version": connection.Version, "interval_minutes": 14, "enabled": true}, 400, nil)
	a.OwnerID = f.bob.ListenerID
	updated := secureRequest(t, f.handler, f.aliceCookie, "PATCH", "/v1/sources/"+a.ID, a, 200, nil)
	var saved domain.Source
	json.Unmarshal(updated.Body.Bytes(), &saved)
	live, _ := f.server.Store.Source(context.Background(), a.ID)
	if live.OwnerID != f.alice.ListenerID {
		t.Fatal("editing reassigned source ownership")
	}
	secureRequest(t, f.handler, f.aliceCookie, "PATCH", "/v1/sources/"+a.ID, a, 409, nil)
	for _, url := range []string{"http://127.0.0.1/feed", "https://user:password@feed.example/rss", "https://feed.example:8080/rss"} {
		secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/sources", map[string]any{"name": "Invalid target", "url": url, "kind": "rss", "access": "public", "enabled": true}, 400, nil)
	}
	secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/sources", map[string]any{"name": "Paid designation", "url": "https://feed.example/rss", "kind": "rss", "access": "paid", "enabled": true}, 400, nil)
	for i := 1; i < domain.OwnedSourceLimit; i++ {
		ownedSource(t, f, f.aliceCookie, fmt.Sprintf("Private wire %d", i), fmt.Sprintf("https://feeds.example/%d/rss", i))
	}
	limited := secureRequest(t, f.handler, f.aliceCookie, "POST", "/v1/sources", map[string]any{"name": "Over the bound", "url": "https://feeds.example/extra/rss", "kind": "rss", "access": "public", "enabled": true}, 400, nil)
	if !strings.Contains(limited.Body.String(), fmt.Sprintf("Keep at most %d active sources.", domain.OwnedSourceLimit)) {
		t.Fatal("source limit message disagrees with its admission limit", limited.Body.String())
	}
	live.Enabled = false
	secureRequest(t, f.handler, f.aliceCookie, "PATCH", "/v1/sources/"+live.ID, live, 200, nil)
	ownedSource(t, f, f.aliceCookie, "Replacement wire", "https://feeds.example/replacement/rss")
}

func TestOwnedAcquisitionIsPrivateUntilExactPublicationSharesEvidence(t *testing.T) {
	f := invitedFixture(t)
	ctx := context.Background()
	a := ownedSource(t, f, f.aliceCookie, "Alpha private connector", "https://alpha.example/private-feed.xml")
	b := ownedSource(t, f, f.bobCookie, "Beta private connector", "https://beta.example/private-feed.xml")
	connA, connB := sourceResearchConnection(t, f, f.aliceCookie, a), sourceResearchConnection(t, f, f.bobCookie, b)
	report := domain.Article{URL: "https://news.example/shared-report", Publisher: a.Name, Title: "University Aurora AI research publishes reproducible measurements", Excerpt: "ALPHA-PRIVATE-ACQUIRED-TEXT", PublishedAt: now.Add(-time.Hour)}
	importStationReports(t, f.server, a, []domain.Article{report})
	report.Publisher, report.Excerpt = b.Name, "BETA-PRIVATE-ACQUIRED-TEXT"
	importStationReports(t, f.server, b, []domain.Article{report})
	stationA, stationB := manualSourceStation(t, f, f.aliceCookie, a, connA), manualSourceStation(t, f, f.bobCookie, b, connB)
	all, _ := f.server.Store.Stories(ctx)
	var private domain.Story
	for _, story := range all {
		if story.AcquisitionScope == f.alice.ListenerID {
			private = story
		}
	}
	if private.ID == "" || private.Sources[0].Excerpt != "ALPHA-PRIVATE-ACQUIRED-TEXT" {
		t.Fatal("another owner's same-URL import rewrote private acquisition")
	}
	for _, cookie := range []*http.Cookie{f.aliceCookie, f.bobCookie} {
		w := secureRequest(t, f.handler, cookie, "GET", "/v1/stories", nil, 200, nil)
		if strings.Contains(w.Body.String(), "PRIVATE-ACQUIRED-TEXT") {
			t.Fatal("raw acquired evidence leaked through published library", w.Body.String())
		}
	}
	secureRequest(t, f.handler, f.bobCookie, "GET", "/v1/stories/"+private.ID, nil, 404, nil)
	secureRequest(t, f.handler, f.bobCookie, "GET", "/v1/admin/reports/"+private.Sources[0].ID, nil, 403, nil)
	path := "/v1/channels/" + stationA.ID
	public := secureRequest(t, f.handler, f.bobCookie, "GET", path, nil, 200, nil)
	if strings.Contains(public.Body.String(), a.ID) || strings.Contains(public.Body.String(), `"curation"`) || strings.Contains(public.Body.String(), connA.TopicID) {
		t.Fatal("station sharing disclosed acquisition settings", public.Body.String())
	}
	for _, route := range []string{path + "/options", "/v1/news/status?channel_id=" + stationA.ID} {
		w := secureRequest(t, f.handler, f.bobCookie, "GET", route, nil, 200, nil)
		if strings.Contains(w.Body.String(), a.ID) || strings.Contains(w.Body.String(), a.Name) || strings.Contains(w.Body.String(), a.URL) {
			t.Fatal("public station view disclosed its owner's raw configuration", w.Body.String())
		}
	}
	secureRequest(t, f.handler, f.bobCookie, "GET", path+"/drafts", nil, 403, nil)
	// Seed a deliberately published private exact transcript. No model creates
	// fixture content, and the future creator draft copies this snapshot only.
	privateStation := f.station
	privateStation.ID, privateStation.SourceIDs = "owned-private-publication", []string{a.ID}
	privateStation, err := f.server.Store.EnsureChannel(ctx, privateStation)
	if err != nil {
		t.Fatal(err)
	}
	contextReport := private.Sources[0]
	contextReport.ID, contextReport.URL, contextReport.Excerpt = domain.Hash("owned-context"), "https://news.example/related-report", "ALPHA-PINNED-CONTEXT"
	segment := domain.Segment{ID: domain.Hash("owned-private-segment"), CacheKey: domain.Hash("owned-private-cache"), ChannelID: privateStation.ID, StoryID: private.ID, Title: private.Title, StoryVersion: private.Version, DevelopmentVersion: private.Development(), CreatedAt: now, Mode: "new", Hosts: privateStation.Hosts, Sources: append(private.Sources, contextReport), ReportIDs: []string{private.Sources[0].ID}, Review: "source-excerpt-preview", Writer: "fixture", Memories: []domain.Memory{{AcquisitionScope: f.alice.ListenerID, StoryID: domain.Hash("owned-context-story"), Title: "Pinned related reporting", Summary: "ALPHA-PINNED-CONTEXT", AsOf: now.Add(-time.Hour), Sources: []domain.Article{contextReport}}}, Turns: []domain.Turn{{HostID: "mara", Kind: "fact", Text: "This fixture cites the exact acquired report.", SourceIDs: []string{private.Sources[0].ID}}, {HostID: "jules", Kind: "question", Text: "How should listeners interpret those measurements?", SourceIDs: []string{}}}}
	show := domain.Show{ID: "owned-private-exact-show", ChannelID: privateStation.ID, CreatedAt: now, Hosts: privateStation.Hosts, Items: []domain.ShowItem{{Position: 0, SegmentID: segment.ID, StoryID: private.ID, Title: private.Title}}}
	if err := f.server.Store.Publish(ctx, show, []domain.Segment{segment}); err != nil {
		t.Fatal(err)
	}
	secureRequest(t, f.handler, f.bobCookie, "GET", "/v1/segments/"+segment.ID, nil, 404, nil)
	w := secureRequest(t, f.handler, f.aliceCookie, "POST", path+"/drafts", map[string]string{"from_segment_id": segment.ID}, 201, nil)
	var draft domain.CreatorDraft
	json.Unmarshal(w.Body.Bytes(), &draft)
	publication := creatorPublishRequest(t, f, stationA, draft, "owned-evidence-shared", "style", "community")
	stored, _ := f.server.Store.Segment(ctx, publication.Segment.ID)
	before := domain.JSONHash(stored)
	if stored.Sources[0].AcquisitionScope != f.alice.ListenerID {
		t.Fatal("response projection rewrote the persisted exact evidence")
	}
	for _, route := range []string{path + "/publications", path + "/publications/" + publication.Publication.ID, "/v1/segments/" + publication.Segment.ID, "/v1/stories?channel_id=" + stationA.ID, "/v1/stories/" + private.ID + "?channel_id=" + stationA.ID} {
		w := secureRequest(t, f.handler, f.bobCookie, "GET", route, nil, 200, nil)
		if !strings.Contains(w.Body.String(), "ALPHA-PRIVATE-ACQUIRED-TEXT") || strings.Contains(w.Body.String(), "BETA-PRIVATE-ACQUIRED-TEXT") || strings.Contains(w.Body.String(), "acquisition_scope") || strings.Contains(w.Body.String(), f.alice.ListenerID) || strings.Contains(w.Body.String(), a.URL) {
			t.Fatal("publication projection lost intended evidence or exposed acquisition identity/configuration", route, w.Body.String())
		}
	}
	selectionPath := "/v1/listeners/" + f.bob.ListenerID + "/stations/" + stationA.ID
	w = secureRequest(t, f.handler, f.bobCookie, "POST", selectionPath+"/selection", map[string]any{}, 200, nil)
	var selected struct {
		Selected     *editorial.ListeningCandidate `json:"selected"`
		SourceHealth struct {
			Connections []any `json:"connections"`
		} `json:"source_health"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &selected); err != nil || selected.Selected == nil || len(selected.SourceHealth.Connections) != 0 {
		t.Fatal("finite listener read lost published candidate or disclosed acquisition connections", w.Body.String(), err)
	}
	w = secureRequest(t, f.handler, f.bobCookie, "POST", selectionPath+"/prepare", map[string]any{"expected_coverage_id": selected.Selected.CoverageID}, 200, nil)
	if strings.Contains(w.Body.String(), "acquisition_scope") || strings.Contains(w.Body.String(), f.alice.ListenerID) || !strings.Contains(w.Body.String(), "ALPHA-PRIVATE-ACQUIRED-TEXT") {
		t.Fatal("finite preparation disclosed acquisition identity or dropped exact evidence", w.Body.String())
	}
	audioPath := "/v1/segments/" + publication.Segment.ID + "/audio"
	get := secureRequest(t, f.handler, f.bobCookie, "GET", audioPath, nil, 200, nil)
	secureRequest(t, f.handler, f.bobCookie, "HEAD", audioPath, nil, 200, nil)
	secureRequest(t, f.handler, f.bobCookie, "GET", audioPath, nil, 206, map[string]string{"Range": "bytes=0-43"})
	secureRequest(t, f.handler, f.bobCookie, "GET", audioPath, nil, 304, map[string]string{"If-None-Match": get.Header().Get("ETag")})
	secureRequest(t, f.handler, f.bobCookie, "GET", selectionPath+"/segments/"+publication.Segment.ID+"/coverage", nil, 200, nil)
	secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/listeners/"+f.bob.ListenerID+"/completed", map[string]any{"completion_id": "shared-owned-evidence-occurrence", "station_id": stationA.ID, "publication_id": selected.Selected.PublicationID, "segment_id": selected.Selected.SegmentID, "coverage": selected.Selected.Coverage}, 200, nil)
	// A source settings edit does not withdraw an explicitly shared publication.
	a.Name, a.URL, a.Enabled = "Renamed private connector", "https://alpha.example/other-feed.xml", false
	secureRequest(t, f.handler, f.aliceCookie, "PATCH", "/v1/sources/"+a.ID, a, 200, nil)
	secureRequest(t, f.handler, f.bobCookie, "GET", audioPath, nil, 200, nil)
	after, _ := f.server.Store.Segment(ctx, publication.Segment.ID)
	if domain.JSONHash(after) != before {
		t.Fatal("source edits rewrote published evidence/audio identity")
	}
	secureRequest(t, f.handler, f.aliceCookie, "POST", path+"/publications/"+publication.Publication.ID+"/withdraw", map[string]any{}, 200, nil)
	secureRequest(t, f.handler, f.bobCookie, "HEAD", audioPath, nil, 404, map[string]string{"If-None-Match": get.Header().Get("ETag"), "Range": "bytes=0-43"})
	// A newly supplied raw report cannot be substituted into another station.
	secureRequest(t, f.handler, f.bobCookie, "POST", "/v1/channels/"+stationB.ID+"/drafts", map[string]string{"from_segment_id": segment.ID}, 404, nil)
}

func TestAdministratorsDoNotSeeOtherListenersOwnFeeds(t *testing.T) {
	f := invitedFixture(t)
	ctx := context.Background()
	a := ownedSource(t, f, f.aliceCookie, "Alpha private connector", "https://alpha.example/private-feed.xml")
	connA := sourceResearchConnection(t, f, f.aliceCookie, a)
	run, err := f.server.Store.BeginFetch(ctx, a, []domain.Connection{connA}, now)
	if err != nil {
		t.Fatal(err)
	}
	importStationReports(t, f.server, a, []domain.Article{{URL: "https://news.example/owned-report", Publisher: a.Name, Title: "University Aurora AI research publishes reproducible measurements", Excerpt: "ALPHA-PRIVATE-ACQUIRED-TEXT", PublishedAt: now.Add(-time.Hour)}})
	stationA := manualSourceStation(t, f, f.aliceCookie, a, connA)
	var report string
	stories, err := f.server.Store.Stories(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, story := range stories {
		if story.AcquisitionScope == f.alice.ListenerID {
			report = story.Sources[0].ID
		}
	}
	if report == "" {
		t.Fatal("fixture report missing")
	}
	operator := auth.Account{Principal: auth.Principal{AccountID: "feed-admin", ListenerID: "feed-admin-listener", Handle: "feed-admin", Role: "admin"}, Active: true, BaseTier: plans.Free, CreatedAt: now}
	if err := f.server.Store.CreateAccount(ctx, operator); err != nil {
		t.Fatal(err)
	}
	admin := loginCookie(t, f.server, f.handler, operator)
	leaks := func(body string) bool {
		return strings.Contains(body, a.ID) || strings.Contains(body, a.Name) || strings.Contains(body, a.URL) || strings.Contains(body, "ALPHA-PRIVATE-ACQUIRED-TEXT")
	}
	for _, route := range []string{"/v1/sources", "/v1/channels/" + stationA.ID + "/options", "/v1/admin/pipeline"} {
		if w := secureRequest(t, f.handler, admin, "GET", route, nil, 200, nil); leaks(w.Body.String()) {
			t.Fatal("an administrator saw another listener's own feed", route, w.Body.String())
		}
	}
	secureRequest(t, f.handler, admin, "GET", fmt.Sprintf("/v1/admin/fetches/%d", run.ID), nil, 404, nil)
	secureRequest(t, f.handler, admin, "GET", "/v1/admin/reports/"+report, nil, 404, nil)
	secureRequest(t, f.handler, admin, "PATCH", "/v1/admin/sources/"+a.ID, a, 404, nil)
	// The owner keeps the feed, and the shared catalog stays in the administrator's view.
	if w := secureRequest(t, f.handler, f.aliceCookie, "GET", "/v1/sources", nil, 200, nil); !strings.Contains(w.Body.String(), a.ID) {
		t.Fatal("the owner lost their own feed", w.Body.String())
	}
	catalog, err := f.server.Store.Sources(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pipeline := secureRequest(t, f.handler, admin, "GET", "/v1/admin/pipeline", nil, 200, nil).Body.String()
	for _, source := range catalog {
		if source.OwnerID == "" && !strings.Contains(pipeline, source.ID) {
			t.Fatal("the administrator lost a catalog feed", source.Name)
		}
	}
}

func TestAccountSourceOptionsListOwnFeedsWithoutAStation(t *testing.T) {
	f := invitedFixture(t)
	a := ownedSource(t, f, f.aliceCookie, "Alpha private connector", "https://alpha.example/private-feed.xml")
	var options struct {
		Sources []struct {
			ID    string `json:"id"`
			Owned bool   `json:"owned"`
			Scope string `json:"scope"`
		} `json:"sources"`
		CanCreateSources bool `json:"can_create_sources"`
		OwnedSourceLimit int  `json:"owned_source_limit"`
	}
	read := func(cookie *http.Cookie) {
		t.Helper()
		w := secureRequest(t, f.handler, cookie, "GET", "/v1/sources/options", nil, 200, nil)
		options.Sources, options.CanCreateSources = nil, false
		if err := json.Unmarshal(w.Body.Bytes(), &options); err != nil {
			t.Fatal(err)
		}
	}
	has := func(id string) bool {
		for _, source := range options.Sources {
			if source.ID == id {
				return true
			}
		}
		return false
	}
	read(f.aliceCookie)
	if !has(a.ID) || !options.CanCreateSources || options.OwnedSourceLimit != domain.OwnedSourceLimit {
		t.Fatalf("the owner's account view lost their feed or its limits: %+v", options)
	}
	catalog := 0
	for _, source := range options.Sources {
		if source.Scope == "catalog" {
			catalog++
		}
	}
	if catalog == 0 {
		t.Fatal("the account view omitted the shared catalog")
	}
	read(f.bobCookie)
	if has(a.ID) {
		t.Fatal("another listener's account view included Alice's own feed")
	}
	secureRequest(t, f.handler, nil, "GET", "/v1/sources/options", nil, 401, nil)
	_, free := planAccount(t, f, "sources-free", plans.Free)
	read(free)
	if options.CanCreateSources {
		t.Fatal("a Free account was offered adding its own feeds")
	}
}

func TestStationHealthIgnoresAnotherOwnersAcquisitionFailure(t *testing.T) {
	f := invitedFixture(t)
	ctx := context.Background()
	a := ownedSource(t, f, f.aliceCookie, "Unrelated private failing wire", "https://alpha.example/failing-feed.xml")
	connA := sourceResearchConnection(t, f, f.aliceCookie, a)
	run, err := f.server.Store.BeginFetch(ctx, a, []domain.Connection{connA}, now)
	if err != nil {
		t.Fatal(err)
	}
	run.Status, run.Error = "error", "Private connector failure detail"
	if err := f.server.Store.FinishFetch(ctx, run, []domain.Connection{connA}, now); err != nil {
		t.Fatal(err)
	}
	b := ownedSource(t, f, f.bobCookie, "Beta healthy wire", "https://beta.example/healthy-feed.xml")
	connB := sourceResearchConnection(t, f, f.bobCookie, b)
	station := manualSourceStation(t, f, f.bobCookie, b, connB)
	run, err = f.server.Store.BeginFetch(ctx, b, []domain.Connection{connB}, now)
	if err != nil {
		t.Fatal(err)
	}
	run.Status = "success"
	if err := f.server.Store.FinishFetch(ctx, run, []domain.Connection{connB}, now); err != nil {
		t.Fatal(err)
	}
	for _, route := range []string{"/v1/news/status?channel_id=" + station.ID, "/v1/listeners/" + f.bob.ListenerID + "/stations/" + station.ID + "/selection"} {
		w := secureRequest(t, f.handler, f.bobCookie, "GET", route, nil, 200, nil)
		if strings.Contains(w.Body.String(), a.Name) || strings.Contains(w.Body.String(), a.URL) || strings.Contains(w.Body.String(), a.ID) || strings.Contains(w.Body.String(), "Private connector failure") || strings.Contains(w.Body.String(), "reporting_unavailable") || strings.Contains(w.Body.String(), `"error"`) {
			t.Fatal("unrelated private acquisition changed station health", w.Body.String())
		}
	}
}

func TestStationHealthUsesTheCurrentSourceAndConnectionVersion(t *testing.T) {
	f := invitedFixture(t)
	ctx := context.Background()
	source := ownedSource(t, f, f.aliceCookie, "Versioned private wire", "https://alpha.example/feed.xml")
	connection := sourceResearchConnection(t, f, f.aliceCookie, source)
	station := manualSourceStation(t, f, f.aliceCookie, source, connection)
	selectionPath := "/v1/listeners/" + f.alice.ListenerID + "/stations/" + station.ID + "/selection"
	finish := func(source domain.Source, connection domain.Connection, status string) {
		run, err := f.server.Store.BeginFetch(ctx, source, []domain.Connection{connection}, now)
		if err != nil {
			t.Fatal(err)
		}
		run.Status = status
		if status == "error" {
			run.Error = "Failure for this exact config"
		}
		if err := f.server.Store.FinishFetch(ctx, run, []domain.Connection{connection}, now); err != nil {
			t.Fatal(err)
		}
	}
	state := func(want string) {
		w := secureRequest(t, f.handler, f.aliceCookie, "GET", selectionPath, nil, 200, nil)
		var value struct {
			SourceHealth struct {
				Connections []struct {
					State string `json:"state"`
				} `json:"connections"`
			} `json:"source_health"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &value); err != nil || len(value.SourceHealth.Connections) != 1 || value.SourceHealth.Connections[0].State != want {
			t.Fatal("current config health mismatch", want, w.Body.String(), err)
		}
	}
	finish(source, connection, "success")
	state("healthy")
	source.URL = "https://alpha.example/new-feed.xml"
	secureRequest(t, f.handler, f.aliceCookie, "PATCH", "/v1/sources/"+source.ID, source, 200, nil)
	source, _ = f.server.Store.Source(ctx, source.ID)
	connections, _ := f.server.Store.Connections(ctx)
	for _, value := range connections {
		if value.SourceID == source.ID && value.TopicID == connection.TopicID {
			connection = value
		}
	}
	if connection.LastSuccess.IsZero() || connection.NextDue.Before(now.Add(15*time.Minute)) {
		t.Fatal("config edit erased history or renewed acquisition opportunity", connection)
	}
	state("unknown")
	news := secureRequest(t, f.handler, f.aliceCookie, "GET", "/v1/news/status?channel_id="+station.ID, nil, 200, nil)
	if !strings.Contains(news.Body.String(), `"error"`) {
		t.Fatal("unchecked new config appeared caught up", news.Body.String())
	}
	run, err := f.server.Store.BeginFetch(ctx, source, []domain.Connection{connection}, now)
	if err != nil {
		t.Fatal(err)
	}
	state("checking")
	run.Status, run.Error = "error", "Current-version failure"
	if err := f.server.Store.FinishFetch(ctx, run, []domain.Connection{connection}, now); err != nil {
		t.Fatal(err)
	}
	state("unavailable")
	source.URL = "https://alpha.example/fixed-feed.xml"
	secureRequest(t, f.handler, f.aliceCookie, "PATCH", "/v1/sources/"+source.ID, source, 200, nil)
	state("unknown")
	options := secureRequest(t, f.handler, f.aliceCookie, "GET", "/v1/channels/"+station.ID+"/options", nil, 200, nil)
	if !strings.Contains(options.Body.String(), `"state":"unknown"`) {
		t.Fatal("owner config retained old failed/healthy state", options.Body.String())
	}
}
