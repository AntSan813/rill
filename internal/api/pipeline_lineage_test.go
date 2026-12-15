package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/store"
)

func TestPipelineLineageAPIReadOnlyDetailsAndValidation(t *testing.T) {
	s, h := setup(t, testSpeech{})
	sources, _ := stationCatalog(t, s)
	importStationReports(t, s, sources[0], []domain.Article{{URL: "https://example.com/lineage-api", Publisher: sources[0].Name, Title: "University AI research reports new measurements", Excerpt: "  Saved feed text.\nOriginal spacing.  ", PublishedAt: now.Add(-time.Hour)}})
	preparedRequest(t, s, h, "POST", "/v1/channels/ai-tech/produce", map[string]int{"count": 1}, 200)
	show, e := s.Store.LatestShow(context.Background(), "ai-tech")
	if e != nil {
		t.Fatal(e)
	}
	segment, e := s.Store.Segment(context.Background(), show.Items[0].SegmentID)
	if e != nil {
		t.Fatal(e)
	}
	writer := &countingWriter{}
	s.Producer.Text = writer
	beforeCounts, _ := s.Store.PipelineCounts(context.Background())
	beforeEvents, _ := s.Store.Events(context.Background(), "", "", 200)
	beforeUsage, _ := s.Store.UsageEvents(context.Background(), time.Time{}, "")
	admin := map[string]string{"X-FinalFM-Admin": "true", "X-FinalFM-Listener": "lineage-admin", "Origin": "http://localhost:5173"}
	response := secureRequest(t, h, nil, "GET", "/v1/admin/pipeline/lineage", nil, 200, admin)
	var graph store.LineageGraph
	if e = json.Unmarshal(response.Body.Bytes(), &graph); e != nil {
		t.Fatal(e)
	}
	if !graph.From.Equal(now.Add(-24*time.Hour)) || !graph.To.Equal(now) || len(graph.Nodes) == 0 || graph.Limit != 500 || !strings.Contains(response.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("map contract %+v", graph)
	}
	for _, node := range []struct{ kind, id string }{{"source", sources[0].ID}, {"article", segment.Sources[0].ID}, {"story", segment.StoryID}, {"segment", segment.ID}, {"station", "ai-tech"}} {
		read := secureRequest(t, h, nil, "GET", "/v1/admin/pipeline/nodes/"+node.kind+"/"+node.id, nil, 200, admin)
		var detail map[string]any
		if e = json.Unmarshal(read.Body.Bytes(), &detail); e != nil {
			t.Fatal(e)
		}
		if detail["kind"] != node.kind || detail["id"] != node.id || detail[node.kind] == nil {
			t.Fatalf("%s payload %s", node.kind, read.Body.String())
		}
		if node.kind == "segment" && (segment.Length == nil || segment.Length.Reason == "" || detail["segment"].(map[string]any)["length_reason"] != segment.Length.Reason) {
			t.Fatalf("new segment length reason not surfaced: %s", read.Body.String())
		}
	}
	for _, suffix := range []string{"?status=made-up", "?from=bad", "?from=2026-10-16T00:00:00Z&to=2026-10-15T00:00:00Z", "?offset=-1", "?from=2020-01-01T00:00:00Z"} {
		secureRequest(t, h, nil, "GET", "/v1/admin/pipeline/lineage"+suffix, nil, 400, admin)
	}
	secureRequest(t, h, nil, "GET", "/v1/admin/pipeline/nodes/unknown/id", nil, 404, admin)
	secureRequest(t, h, nil, "GET", "/v1/admin/pipeline/lineage?station_id=unknown", nil, 404, admin)
	for _, path := range []string{"/v1/admin/pipeline/lineage", "/v1/admin/pipeline/nodes/segment/" + segment.ID} {
		secureRequest(t, h, nil, "GET", path, nil, 403, nil)
	}
	secureRequest(t, h, nil, "GET", "/v1/admin/pipeline/lineage?station_id=ai-tech&source_id="+sources[0].ID+"&status=aired", nil, 200, admin)
	afterCounts, _ := s.Store.PipelineCounts(context.Background())
	afterEvents, _ := s.Store.Events(context.Background(), "", "", 200)
	afterUsage, _ := s.Store.UsageEvents(context.Background(), time.Time{}, "")
	if writer.calls.Load() != 0 || domain.JSONHash(beforeCounts) != domain.JSONHash(afterCounts) || len(beforeEvents) != len(afterEvents) || len(beforeUsage) != len(afterUsage) {
		t.Fatal("map/details called providers or wrote pipeline records")
	}
}
func TestPipelineLineageInvitedAdministratorAndScope(t *testing.T) {
	f := invitedFixture(t)
	ctx := context.Background()
	account := auth.Account{Principal: auth.Principal{AccountID: "lineage-admin", ListenerID: "lineage-admin-listener", Handle: "lineage-admin", Role: "admin"}, Active: true, BaseTier: plans.Free, CreatedAt: now}
	if e := f.server.Store.CreateAccount(ctx, account); e != nil {
		t.Fatal(e)
	}
	admin := loginCookie(t, f.server, f.handler, account)
	for _, path := range []string{"/v1/admin/pipeline/lineage", "/v1/admin/pipeline/nodes/story/" + f.segment.StoryID} {
		secureRequest(t, f.handler, nil, http.MethodGet, path, nil, 401, nil)
		secureRequest(t, f.handler, f.bobCookie, http.MethodGet, path, nil, 403, map[string]string{"X-FinalFM-Admin": "true"})
	}
	mapResponse := secureRequest(t, f.handler, admin, http.MethodGet, "/v1/admin/pipeline/lineage", nil, 200, nil)
	if strings.Contains(mapResponse.Body.String(), f.station.Name) || strings.Contains(mapResponse.Body.String(), f.segment.ID) {
		t.Fatal("administrator graph exposed a private station/segment")
	}
	secureRequest(t, f.handler, admin, "GET", "/v1/admin/pipeline/nodes/station/"+f.station.ID, nil, 404, nil)
	secureRequest(t, f.handler, admin, "GET", "/v1/admin/pipeline/nodes/segment/"+f.segment.ID, nil, 404, nil)
	secureRequest(t, f.handler, admin, "GET", "/v1/admin/pipeline/lineage?station_id="+f.station.ID, nil, 404, nil)
	owned := ownedSource(t, f, f.aliceCookie, "Private lineage feed", "https://private.example/lineage.xml")
	secureRequest(t, f.handler, admin, "GET", "/v1/admin/pipeline/nodes/source/"+owned.ID, nil, 404, nil)
	secureRequest(t, f.handler, admin, "GET", "/v1/admin/pipeline/lineage?source_id="+owned.ID, nil, 404, nil)
}
