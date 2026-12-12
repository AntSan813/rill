package api_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

func TestStoryEvidenceReadsAgreeWithLibraryAndRetainStoredCitationPool(t *testing.T) {
	for _, invited := range []bool{false, true} {
		t.Run(map[bool]string{false: "local", true: "invited listener"}[invited], func(t *testing.T) {
			s, h := setup(t, providers.DisabledSpeech{})
			var segment domain.Segment
			var show domain.Show
			get := func(path string) *httptest.ResponseRecorder { return request(t, h, "GET", path, nil, 200) }
			if invited {
				f := invitedFixture(t)
				s, show, segment = f.server, f.show, f.segment
				get = func(path string) *httptest.ResponseRecorder {
					return secureRequest(t, f.handler, f.aliceCookie, "GET", path, nil, 200, nil)
				}
				var manifest domain.Show
				if err := json.Unmarshal(get("/v1/shows/"+show.ID).Body.Bytes(), &manifest); err != nil || manifest.Items[0].Selection == nil {
					t.Fatal("listener show response lost the existing selection explanation", err)
				}
				var selection struct {
					Selected *struct {
						Selection *domain.Selection `json:"selection"`
					} `json:"selected"`
				}
				if err := json.Unmarshal(get("/v1/listeners/"+f.alice.ListenerID+"/stations/"+f.station.ID+"/selection").Body.Bytes(), &selection); err != nil || selection.Selected == nil || selection.Selected.Selection == nil {
					t.Fatal("listener selection response lost the existing explanation", err)
				}
			} else {
				show = importedShow(t, s, h)
				var err error
				segment, err = s.Store.Segment(context.Background(), show.Items[0].SegmentID)
				if err != nil {
					t.Fatal(err)
				}
			}
			background := domain.Article{ID: "background-report", Publisher: "Earlier News", Title: "Earlier background", PublishedAt: now.Add(-24 * time.Hour)}
			segment.ID, segment.CacheKey = domain.Hash("mixed-evidence", segment.ID), domain.Hash("mixed-cache", segment.ID)
			segment.CreatedAt = segment.CreatedAt.Add(time.Second)
			segment.Sources = append(segment.Sources, background)
			segment.Memories = []domain.Memory{{StoryID: "earlier-story", Title: "Earlier coverage", Sources: []domain.Article{background}, AsOf: background.PublishedAt}}
			show.ID, show.CreatedAt = domain.Hash("mixed-show", show.ID), segment.CreatedAt
			show.Items = append([]domain.ShowItem{}, show.Items...)
			show.Items[0].SegmentID = segment.ID
			if err := s.Store.Publish(context.Background(), show, []domain.Segment{segment}); err != nil {
				t.Fatal(err)
			}
			before := domain.JSONHash(segment)
			check := func(value domain.Segment) {
				t.Helper()
				if value.ReportingSources == nil || len(*value.ReportingSources) != 1 || (*value.ReportingSources)[0].ID != segment.ReportIDs[0] || len(value.Sources) != 2 || len(value.Memories) != 1 || value.Memories[0].Sources[0].ID != background.ID {
					t.Fatal("reporting and background were mixed in an API read", value)
				}
			}
			var wire domain.Segment
			if err := json.Unmarshal(get("/v1/segments/"+segment.ID).Body.Bytes(), &wire); err != nil {
				t.Fatal(err)
			}
			check(wire)
			var detail struct {
				Story    domain.Story     `json:"story"`
				Segments []domain.Segment `json:"segments"`
			}
			if err := json.Unmarshal(get("/v1/stories/"+segment.StoryID+"?channel_id="+show.ChannelID).Body.Bytes(), &detail); err != nil {
				t.Fatal(err)
			}
			found := false
			for _, value := range detail.Segments {
				if value.ID == segment.ID {
					check(value)
					found = true
				}
			}
			if !found {
				t.Fatal("story history lost the publication")
			}
			var library []domain.Story
			if err := json.Unmarshal(get("/v1/stories?channel_id="+show.ChannelID).Body.Bytes(), &library); err != nil {
				t.Fatal(err)
			}
			if len(library) != 1 || len(library[0].Sources) != len(*wire.ReportingSources) || library[0].Version != wire.StoryVersion {
				t.Fatal("same-version library and reporting source counts disagree", library, wire)
			}
			stored, err := s.Store.Segment(context.Background(), segment.ID)
			if err != nil || domain.JSONHash(stored) != before {
				t.Fatal("API reads changed the immutable citation pool", stored, err)
			}
		})
	}
}

func TestLibraryCountUsesExactSameVersionReportingAndLeavesNewerEvidenceCurrent(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	article := domain.Article{URL: "https://example.com/first", Publisher: "Example", Title: "A university AI research experiment reports smaller model measurements", Excerpt: "Fictional research evidence.", PublishedAt: now.Add(-time.Hour)}
	other := article
	other.URL = "https://example.com/corroboration"
	request(t, h, "POST", "/v1/sources/import", map[string]any{"articles": []domain.Article{article, other}}, 200)
	read := func() domain.Story {
		t.Helper()
		var values []domain.Story
		if err := json.Unmarshal(request(t, h, "GET", "/v1/stories?channel_id=ai-tech", nil, 200).Body.Bytes(), &values); err != nil || len(values) != 1 {
			t.Fatal("expected one grouped fixture story", values, err)
		}
		return values[0]
	}
	story := read()
	if len(story.Sources) != 2 {
		t.Fatal("fixture needs two current reports", story)
	}
	segment := domain.Segment{ID: "scoped-reporting", CacheKey: "scoped-reporting", ChannelID: "ai-tech", StoryID: story.ID, StoryVersion: story.Version, Title: story.Title, Sources: story.Sources[:1], ReportIDs: []string{story.Sources[0].ID}, CreatedAt: now, Mode: "new", Hosts: domain.DefaultChannel().Hosts}
	show := domain.Show{ID: "scoped-reporting-show", ChannelID: segment.ChannelID, CreatedAt: now, Hosts: segment.Hosts, Items: []domain.ShowItem{{SegmentID: segment.ID, StoryID: story.ID, Title: story.Title}}}
	if err := s.Store.Publish(context.Background(), show, []domain.Segment{segment}); err != nil {
		t.Fatal(err)
	}
	if got := read(); got.Version != segment.StoryVersion || len(got.Sources) != 1 || got.Sources[0].ID != segment.ReportIDs[0] {
		t.Fatal("same-version library count ignored the exact reporting snapshot", got)
	}
	article.Excerpt = "New fictional evidence adds measured results and explains their limits."
	request(t, h, "POST", "/v1/sources/import", map[string]any{"articles": []domain.Article{article}}, 200)
	if got := read(); got.Version <= segment.StoryVersion || len(got.Sources) != 2 {
		t.Fatal("newer unaired evidence was replaced with old reporting", got)
	}
}
