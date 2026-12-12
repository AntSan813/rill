package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/api"
	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
)

type sharedListeningFixture struct {
	server   *api.Server
	handler  http.Handler
	listener auth.Account
	cookie   *http.Cookie
	stations []domain.Channel
	segment  domain.Segment
	speech   *catalogSpeech
}

func sharedListening(t *testing.T) sharedListeningFixture {
	t.Helper()
	ctx := context.Background()
	speech := &catalogSpeech{}
	s, _ := setup(t, speech)
	s.Producer.Text = unusedMeteredText{}
	service, err := auth.New(s.Store, secureOrigin)
	if err != nil {
		t.Fatal(err)
	}
	service.Now = func() time.Time { return now }
	listener, err := service.CreateAccount(ctx, "shared-recording-listener", "listener", "")
	if err != nil {
		t.Fatal(err)
	}
	owner, err := service.CreateAccount(ctx, "shared-recording-owner", "listener", "")
	if err != nil {
		t.Fatal(err)
	}
	stations := []domain.Channel{}
	for _, id := range []string{"shared-a", "shared-b", "unrelated-c", "private-d"} {
		channel := domain.DefaultChannel()
		channel.ID, channel.OwnerID, channel.Visibility = id, owner.ListenerID, "community"
		if id == "private-d" {
			channel.Visibility = "private"
		}
		channel, err = s.Store.CreateChannel(ctx, channel)
		if err != nil {
			t.Fatal(err)
		}
		stations = append(stations, channel)
	}
	if _, err = s.Store.Import(ctx, []domain.Article{articleForSharedListening()}, now); err != nil {
		t.Fatal(err)
	}
	stories, err := s.Store.Stories(ctx)
	if err != nil || len(stories) != 1 {
		t.Fatal("missing shared recording fixture story", err)
	}
	story := stories[0]
	segment := domain.Segment{ID: "shared-listening-segment", CacheKey: "shared-listening-cache", ChannelID: stations[0].ID, StoryID: story.ID, StoryVersion: story.Version, DevelopmentVersion: story.Development(), Title: story.Title, Hosts: stations[0].Hosts, Sources: story.Sources, CreatedAt: now}
	for _, channel := range []domain.Channel{stations[0], stations[1], stations[3]} {
		coverage := domain.AutomaticCoverage(channel.ID, story.ID, "new", nil, now)
		show := domain.Show{ID: "shared-listening-show-" + channel.ID, ChannelID: channel.ID, Hosts: channel.Hosts, CreatedAt: now, Items: []domain.ShowItem{{Position: 0, SegmentID: segment.ID, StoryID: story.ID, Title: story.Title, Coverage: &coverage}}}
		if err = s.Store.Publish(ctx, show, []domain.Segment{segment}); err != nil {
			t.Fatal(err)
		}
	}
	s.Auth = service
	h := s.Handler()
	return sharedListeningFixture{server: s, handler: h, listener: listener, cookie: loginCookie(t, s, h, listener), stations: stations, segment: segment, speech: speech}
}

func articleForSharedListening() domain.Article {
	return domain.Article{URL: "https://fixture.example/shared-listening", Publisher: "Fixture reports", Title: "A fictional shared technology recording", Excerpt: "Fixture evidence for station-specific listening attribution.", PublishedAt: now.Add(-time.Hour)}
}

func TestSharedRecordingHeartbeatUsesReportedStationAndRejectsOtherAssociations(t *testing.T) {
	f := sharedListening(t)
	// Both public associations are authorized. Lexical discovery chooses A;
	// the explicit playback occurrence belongs to B and must remain on B.
	for _, station := range f.stations[:2] {
		secureRequest(t, f.handler, f.cookie, "GET", "/v1/channels/"+station.ID, nil, 200, nil)
	}
	station := f.stations[1].ID
	body := store.ListeningHeartbeat{StationID: &station, Segments: []store.ListeningSegment{{SegmentID: f.segment.ID}}}
	path := "/v1/listeners/" + f.listener.ListenerID + "/sessions/shared-at-b"
	secureRequest(t, f.handler, f.cookie, "POST", path, body, 200, nil)
	f.server.Now = func() time.Time { return now.Add(3 * time.Second) }
	body.ListenedMS, body.Segments[0].ListenedMS, body.Ended = 3000, 3000, true
	w := secureRequest(t, f.handler, f.cookie, "POST", path, body, 200, nil)
	var accepted store.ListeningSession
	if err := json.Unmarshal(w.Body.Bytes(), &accepted); err != nil || accepted.StationID == nil || *accepted.StationID != station || accepted.ListenedMS != 3000 {
		t.Fatal("accepted heartbeat lost selected station attribution", accepted, err)
	}
	secureRequest(t, f.handler, f.cookie, "POST", path, body, 200, nil)
	insights, err := f.server.Store.ListenerInsights(context.Background(), f.listener.ListenerID, 7, f.server.Now())
	if err != nil || insights.Total.ListenedMS != 3000 || len(insights.Stations) != 1 || insights.Stations[0].StationID == nil || *insights.Stations[0].StationID != station || insights.Stations[0].ListenedMS != 3000 {
		t.Fatal("persisted activity went to the first association or counted retries", insights, err)
	}
	for _, target := range f.stations[2:] {
		other := target.ID
		invalid := store.ListeningHeartbeat{StationID: &other, Segments: []store.ListeningSegment{{SegmentID: f.segment.ID}}}
		secureRequest(t, f.handler, f.cookie, "POST", "/v1/listeners/"+f.listener.ListenerID+"/sessions/denied-"+target.ID, invalid, 404, map[string]string{"X-FinalFM-Admin": "true"})
	}
	after, err := f.server.Store.ListenerInsights(context.Background(), f.listener.ListenerID, 7, f.server.Now())
	if err != nil || domain.JSONHash(after) != domain.JSONHash(insights) || f.speech.calls.Load() != 0 {
		t.Fatal("denied associations wrote listening or generated speech", err)
	}
}

func TestSharedRecordingStandaloneHeartbeatRetainsUnassignedStation(t *testing.T) {
	f := sharedListening(t)
	body := store.ListeningHeartbeat{Segments: []store.ListeningSegment{{SegmentID: f.segment.ID}}}
	path := "/v1/listeners/" + f.listener.ListenerID + "/sessions/standalone-shared"
	secureRequest(t, f.handler, f.cookie, "POST", path, body, 200, nil)
	f.server.Now = func() time.Time { return now.Add(time.Second) }
	body.ListenedMS, body.Segments[0].ListenedMS, body.Ended = 1000, 1000, true
	w := secureRequest(t, f.handler, f.cookie, "POST", path, body, 200, nil)
	var accepted store.ListeningSession
	if err := json.Unmarshal(w.Body.Bytes(), &accepted); err != nil || accepted.StationID != nil || accepted.ListenedMS != 1000 {
		t.Fatal("standalone activity inherited an arbitrary station", accepted, err)
	}
	insights, err := f.server.Store.ListenerInsights(context.Background(), f.listener.ListenerID, 7, f.server.Now())
	if err != nil || insights.Total.ListenedMS != 1000 || len(insights.Stations) != 1 || insights.Stations[0].StationID != nil || f.speech.calls.Load() != 0 {
		t.Fatal("standalone compatibility was lost", insights, err)
	}
}
