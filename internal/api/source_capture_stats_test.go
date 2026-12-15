package api_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

func TestSourceCaptureStatsShowRecentActualAttemptsAndRequireAdministrator(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	source := saveArticleSource(t, s.Store, "Capture statistics fixture", "capture.example", "", "public", &domain.FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{"capture.example"}})
	for _, item := range []struct {
		path, status, failure string
		at                    time.Time
	}{
		{"acquired", "acquired", "", now.Add(-time.Hour)},
		{"failed", "fetch_failed", "permanent_http_403", now.Add(-2 * time.Hour)},
		{"budget", "limit_reached", "refresh_request_limit", now.Add(-time.Hour)},
		{"old", "fetch_failed", "transient_http_503", now.Add(-8 * 24 * time.Hour)},
	} {
		report := domain.Article{URL: "https://capture.example/" + item.path, Title: "Fictional AI capture " + item.path, Publisher: source.Name, Excerpt: "Fictional feed summary.", PublishedAt: item.at}
		capture := &domain.FullerEvidence{Status: item.status, SourceID: source.ID, SourceVersion: source.Version, PolicySHA256: source.FullerEvidencePolicyHash(), URL: report.URL, CheckedAt: item.at, FailureCode: item.failure}
		if item.status == "acquired" {
			capture.Text, capture.Extractor, capture.AcquiredAt = "Fictional saved article text.", "html-main-v1", item.at
			capture.TextSHA256 = domain.SHA256Bytes([]byte(capture.Text))
			capture.ContentSHA256 = domain.SHA256Bytes([]byte("<article>" + capture.Text + "</article>"))
		}
		report.FullerEvidence = capture
		if _, err := s.Store.ImportSource(context.Background(), source, nil, []domain.Article{report}, 0, item.at); err != nil {
			t.Fatal(err)
		}
	}
	s.AllowedOrigins = append(s.AllowedOrigins, secureOrigin)
	w := secureRequest(t, h, nil, "GET", "/v1/admin/sources/capture-stats", nil, 200, articleAdminHeaders)
	var response struct {
		From, To time.Time
		Sources  []struct {
			SourceID          string     `json:"source_id"`
			Attempted         int        `json:"attempted"`
			Acquired          int        `json:"acquired"`
			MostCommonFailure string     `json:"most_common_failure"`
			FirstRecordedAt   *time.Time `json:"first_recorded_at"`
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if !response.From.Equal(now.Add(-7*24*time.Hour)) || !response.To.Equal(now) {
		t.Fatal("capture statistics lost their seven-day window", w.Body.String())
	}
	var found bool
	for _, value := range response.Sources {
		if value.SourceID == source.ID {
			found = true
			if value.Acquired != 1 || value.Attempted != 2 || value.MostCommonFailure != "permanent_http_403" {
				t.Fatal("capture rate counted a budget fallback or stale attempt", w.Body.String())
			}
			if value.FirstRecordedAt == nil || !value.FirstRecordedAt.Equal(now.Add(-8*24*time.Hour)) {
				t.Fatal("statistics omitted the first recorded attempt outside the current window", w.Body.String())
			}
		}
	}
	if !found || w.Header().Get("Cache-Control") != "private, no-store" || strings.Contains(w.Body.String(), "Fictional saved article text") {
		t.Fatal("capture statistics omitted a source or exposed article text", w.Body.String())
	}
	secureRequest(t, h, nil, "GET", "/v1/admin/sources/capture-stats", nil, 403, nil)
	f := invitedFixture(t)
	secureRequest(t, f.handler, f.aliceCookie, "GET", "/v1/admin/sources/capture-stats", nil, 403, articleAdminHeaders)
	secureRequest(t, f.handler, nil, "GET", "/v1/admin/sources/capture-stats", nil, 401, articleAdminHeaders)
}

func TestSourceCaptureStatsCachesForThirtySecondsAndRechecksAuthorization(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	s.AllowedOrigins = append(s.AllowedOrigins, secureOrigin)
	clock := now
	s.Now = func() time.Time { return clock }
	path := "/v1/admin/sources/capture-stats"
	first := secureRequest(t, h, nil, "GET", path, nil, 200, articleAdminHeaders)
	source := saveArticleSource(t, s.Store, "Later statistics fixture", "later.example", "", "public", nil)
	clock = now.Add(29 * time.Second)
	cached := secureRequest(t, h, nil, "GET", path, nil, 200, articleAdminHeaders)
	if cached.Body.String() != first.Body.String() {
		t.Fatalf("statistics query was repeated inside its 30-second cache window:\nbefore %s\nafter %s", first.Body.String(), cached.Body.String())
	}
	secureRequest(t, h, nil, "GET", path, nil, 403, nil)
	clock = now.Add(30 * time.Second)
	fresh := secureRequest(t, h, nil, "GET", path, nil, 200, articleAdminHeaders)
	if fresh.Body.String() == first.Body.String() || !strings.Contains(fresh.Body.String(), source.ID) {
		t.Fatal("statistics cache failed to expire at 30 seconds", fresh.Body.String())
	}
	if fresh.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal("server cache enabled browser caching of private statistics")
	}
}

func TestSourceCaptureStatsCacheKeepsActorsSeparate(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	s.AllowedOrigins = append(s.AllowedOrigins, secureOrigin)
	alice := saveArticleSource(t, s.Store, "Alice statistics fixture", "alice.example", "alice", "public", nil)
	bob := saveArticleSource(t, s.Store, "Bob statistics fixture", "bob.example", "bob", "public", nil)
	for _, actor := range []string{"alice", "bob", "alice"} {
		response := secureRequest(t, h, nil, "GET", "/v1/admin/sources/capture-stats", nil, 200, map[string]string{"X-FinalFM-Admin": "true", "X-FinalFM-Listener": actor})
		own, other := alice, bob
		if actor == "bob" {
			own, other = bob, alice
		}
		if !strings.Contains(response.Body.String(), own.ID) || strings.Contains(response.Body.String(), other.ID) {
			t.Fatal("statistics cache crossed an owner's source scope", actor, response.Body.String())
		}
	}
}
