package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
)

func authenticatedHeartbeat(account auth.Account, station, segment string, ms int64) store.ListeningHeartbeat {
	value := heartbeat(station, segment, ms, false)
	value.AuthenticatedAccountID = account.AccountID
	return value
}

func TestOwnerInsightsUsePinnedAccountProvenanceExactTimeAndTreatmentIntroductions(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	if err := db.EnsureListenerSchema(ctx, now.Add(-50*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	station := creatorStationFixture(t, db, "owner-insights")
	draft, err := db.CreateCreatorDraft(ctx, domain.CreatorDraft{ID: "audience-content", StationID: station.ID, Content: creatorContent()}, "alice", false, now)
	if err != nil {
		t.Fatal(err)
	}
	published, err := db.PublishCreatorDraft(ctx, station.ID, draft.ID, "alice", "handle", false, store.CreatorPublishRequest{Revision: 1, SettingsVersion: 1, RequestID: "initial", ChangeKind: "style"}, now)
	if err != nil {
		t.Fatal(err)
	}
	segment := published.Segment.ID
	// Local activity predates the explicit account mapping. Continuing this
	// same session while signed in must never relabel its old or new time.
	if _, err := db.RecordListening(ctx, "bob", "prototype", heartbeat(station.ID, segment, 0, false), now.Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.RecordListening(ctx, "bob", "prototype", heartbeat(station.ID, segment, 11000, false), now.Add(-2*time.Hour+11*time.Second)); err != nil {
		t.Fatal(err)
	}
	service := &auth.Service{Repository: db, Now: func() time.Time { return now }}
	accounts := map[string]auth.Account{}
	for _, listener := range []string{"alice", "bob", "carol", "dana"} {
		account, err := service.CreateAccount(ctx, listener+"-test-handle", "listener", listener)
		if err != nil {
			t.Fatal(err)
		}
		accounts[listener] = account
	}
	if _, err := db.RecordListening(ctx, "bob", "prototype", authenticatedHeartbeat(accounts["bob"], station.ID, segment, 16000), now.Add(-2*time.Hour+16*time.Second)); err != nil {
		t.Fatal(err)
	}
	record := func(listener, session, stationID string, start time.Time, ms int64) {
		t.Helper()
		account := accounts[listener]
		if _, err := db.RecordListening(ctx, listener, session, authenticatedHeartbeat(account, stationID, segment, 0), start); err != nil {
			t.Fatal(err)
		}
		input := authenticatedHeartbeat(account, stationID, segment, ms)
		for range 2 {
			if _, err := db.RecordListening(ctx, listener, session, input, start.Add(time.Duration(ms)*time.Millisecond)); err != nil {
				t.Fatal(err)
			}
		}
	}
	record("bob", "one", station.ID, now.Add(-time.Hour), 60000)
	record("bob", "two", station.ID, now.Add(-30*time.Minute), 9000)
	record("carol", "one", station.ID, now.Add(-2*time.Minute), 500)
	record("alice", "self", station.ID, now.Add(-3*time.Minute), 120000)
	record("carol", "standalone", "", now.Add(-4*time.Minute), 2000)
	if err := db.SetAccountTestTraffic(ctx, accounts["dana"].AccountID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := db.RecordListening(ctx, "dana", "flagged", authenticatedHeartbeat(accounts["dana"], station.ID, segment, 0), now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := db.SetAccountTestTraffic(ctx, accounts["dana"].AccountID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := db.RecordListening(ctx, "dana", "flagged", authenticatedHeartbeat(accounts["dana"], station.ID, segment, 8000), now.Add(-time.Minute+8*time.Second)); err != nil {
		t.Fatal(err)
	}
	record("dana", "future-real", station.ID, now.Add(-20*time.Second), 2500)
	record("bob", "outside-window", station.ID, now.Add(-40*24*time.Hour), 60000)
	if _, err := db.RecordListening(ctx, "bob", "wrong-account", authenticatedHeartbeat(accounts["carol"], station.ID, segment, 0), now); !errors.Is(err, store.ErrInvalidListening) {
		t.Fatal("wrong principal linked to listener", err)
	}
	// The old treatment's recent style/correction revisions do not count as an
	// introduction; an explicit new treatment does count once.
	older, err := db.CreateCreatorDraft(ctx, domain.CreatorDraft{ID: "older-treatment", StationID: station.ID, Content: creatorContent()}, "alice", false, now.Add(-40*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for i, revision := range []struct {
		at   time.Time
		kind string
	}{
		{now.Add(-40 * 24 * time.Hour), "style"},
		{now.Add(-time.Hour), "style"},
		{now.Add(-30 * time.Minute), "correction"},
		{now.Add(-10 * time.Minute), "treatment"},
	} {
		if i > 0 {
			older.Content.Context = revision.kind
			older, err = db.SaveCreatorDraft(ctx, station.ID, older.ID, "alice", false, older.Revision, older.Content, revision.at)
			if err != nil {
				t.Fatal(err)
			}
		}
		if _, err := db.PublishCreatorDraft(ctx, station.ID, older.ID, "alice", "handle", false, store.CreatorPublishRequest{Revision: older.Revision, SettingsVersion: 1, RequestID: "older-" + revision.kind + "-" + revision.at.Format("20060102T150405"), ChangeKind: revision.kind}, revision.at); err != nil {
			t.Fatal(err)
		}
	}
	value, err := db.OwnerInsights(ctx, station.ID, "alice", false, now)
	if err != nil || value.AuthenticatedListeners != 3 || value.ListenedMS != 72000 || value.ListeningMinutes != 1.2 || value.AudienceAttributionComplete || !value.PublicationLineageComplete || value.PublishedTreatments == nil || *value.PublishedTreatments != 2 {
		t.Fatal("owner totals changed provenance/time/lineage", value, err)
	}
	if _, err := db.OwnerInsights(ctx, station.ID, "bob", false, now); !errors.Is(err, store.ErrOwnerRequired) {
		t.Fatal("visible station exposed owner audience", err)
	}
	if err := db.SetAccountTestTraffic(ctx, "does-not-exist", true); !errors.Is(err, auth.ErrAccountNotFound) {
		t.Fatal("operator flag created an unknown account", err)
	}
	// Independently tracked listener time still reconciles, but unknown legacy
	// time is deliberately absent from the authenticated owner aggregate.
	bob, err := db.ListenerInsights(ctx, "bob", 30, now)
	if err != nil || bob.Total.ListenedMS != 85000 {
		t.Fatal("existing measured time was rewritten", bob.Total, err)
	}
}

func TestOwnerInsightsLegacyAutomaticLineageStaysUnknown(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	listeningFixture(t, db, now)
	value, err := db.OwnerInsights(ctx, "station-one", "", true, now)
	if err != nil || value.PublishedTreatments != nil || value.PublicationLineageComplete || value.PublicationIncompleteReason == "" {
		t.Fatal("legacy automatic cast/scripts invented a precise total", value, err)
	}
}

func TestOwnerInsightsVerifiedAutomaticCoverageRetainsOriginalIntroduction(t *testing.T) {
	ctx := context.Background()
	db := database(t)
	if err := db.EnsureListenerSchema(ctx, now); err != nil {
		t.Fatal(err)
	}
	channel := domain.DefaultChannel()
	channel.ID, channel.OwnerID, channel.Visibility = "verified-automatic", "alice", "community"
	channel, err := db.CreateChannel(ctx, channel)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Import(ctx, []domain.Article{article("https://example.com/verified-automatic", "A fictional automatic coverage experiment")}, now); err != nil {
		t.Fatal(err)
	}
	stories, _ := db.Stories(ctx)
	story := stories[0]
	publish := func(id string, coverage domain.StationCoverage, at time.Time) domain.StationCoverage {
		t.Helper()
		segment := domain.Segment{ID: id, CacheKey: id, StoryID: story.ID, StoryVersion: story.Version, DevelopmentVersion: story.Development(), Title: story.Title, CreatedAt: at}
		coverage.SegmentID, coverage.PublicationID, coverage.AssociatedAt = id, domain.AutomaticPublicationID(channel.ID, id), at
		coverage.GlobalDevelopment = segment.Development()
		show := domain.Show{ID: "show-" + id, ChannelID: channel.ID, CreatedAt: at, Items: []domain.ShowItem{{Position: 0, SegmentID: id, StoryID: story.ID, Coverage: &coverage}}}
		if err := db.Publish(ctx, show, []domain.Segment{segment}); err != nil {
			t.Fatal(err)
		}
		return coverage
	}
	oldAt := now.Add(-40 * 24 * time.Hour)
	initial := publish("first-automatic", domain.AutomaticCoverage(channel.ID, story.ID, "new", nil, oldAt), oldAt)
	style := publish("different-cast-same-coverage", domain.AutomaticCoverage(channel.ID, story.ID, "recap", &initial, now), now.Add(-time.Hour))
	value, err := db.OwnerInsights(ctx, channel.ID, "alice", false, now)
	if err != nil || !value.PublicationLineageComplete || value.PublishedTreatments == nil || *value.PublishedTreatments != 0 {
		t.Fatal("forward style/cast rewrite counted old treatment as new", value, err)
	}
	publish("next-development", domain.AutomaticCoverage(channel.ID, story.ID, "update", &style, now), now)
	value, err = db.OwnerInsights(ctx, channel.ID, "alice", false, now)
	if err != nil || !value.PublicationLineageComplete || value.PublishedTreatments == nil || *value.PublishedTreatments != 1 {
		t.Fatal("forward station development did not introduce one treatment", value, err)
	}
}
