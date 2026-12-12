package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/api"
	"github.com/AntSan813/rill/internal/editorial"
)

// Queue and historical-recording fixtures explicitly prepare scripts, leaving
// speech untouched so cached-media tests can exercise their own render boundary.
func prepareFixtureScripts(t *testing.T, s *api.Server, station, actor string, body any) {
	t.Helper()
	var count struct {
		Count int `json:"count"`
	}
	raw, _ := json.Marshal(body)
	_ = json.Unmarshal(raw, &count)
	if count.Count == 0 {
		count.Count = 5
	}
	channel, err := s.Store.Channel(context.Background(), station)
	if err != nil {
		t.Fatal(err)
	}
	if channel.ManualPublication() {
		return
	}
	p := s.Producer
	if p.SnapshotChannel().ID != station {
		p = &editorial.Producer{Store: s.Store, Channel: channel, Text: s.Producer.Text, Models: s.Models, Memory: s.Producer.Memory, Now: s.Now, Admission: s.Production}
	}
	pool, err := p.ListeningPool(context.Background(), actor, false, s.Now())
	if err != nil {
		t.Fatal(err)
	}
	preview, err := p.Preview(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, choice := range preview.Items[:min(count.Count, len(preview.Items))] {
		for _, candidate := range pool {
			if candidate.StoryID == choice.StoryID {
				if _, err := p.PrepareListening(context.Background(), candidate.CoverageID, actor, false); err != nil {
					t.Fatal(err)
				}
				break
			}
		}
	}
}

func preparedRequest(t *testing.T, s *api.Server, h http.Handler, method, path string, body any, status int) *httptest.ResponseRecorder {
	t.Helper()
	prepareFixtureScripts(t, s, strings.Split(path, "/")[3], "", body)
	return request(t, h, method, path, body, status)
}

func preparedActorRequest(t *testing.T, s *api.Server, h http.Handler, actor, method, path string, body any, status int) *httptest.ResponseRecorder {
	t.Helper()
	prepareFixtureScripts(t, s, strings.Split(path, "/")[3], actor, body)
	return actorRequest(t, h, actor, method, path, body, status)
}
