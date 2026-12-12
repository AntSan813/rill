package api_test

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/insights"
	"github.com/AntSan813/rill/internal/usage"
)

func insightRange(from, to time.Time) string {
	return url.Values{"from": {from.Format(time.RFC3339Nano)}, "to": {to.Format(time.RFC3339Nano)}}.Encode()
}

func TestInsightMetricAPIAuthValidationComparisonPagingAndPrivacy(t *testing.T) {
	f := invitedFixture(t)
	admin, err := f.server.Auth.CreateAccount(context.Background(), "insight-admin", "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	cookie := loginCookie(t, f.server, f.handler, admin)
	from, to := now.Add(-time.Hour), now.Add(time.Hour)
	window := insightRange(from, to)
	for _, path := range []string{"/v1/admin/insights/catalog", "/v1/admin/insights/metrics?" + window, "/v1/admin/insights/metrics/provider_attempts/breakdown?by=provider&" + window, "/v1/admin/insights/metrics/provider_attempts/records?" + window} {
		secureRequest(t, f.handler, nil, "GET", path, nil, 401, nil)
		secureRequest(t, f.handler, f.bobCookie, "GET", path, nil, 403, map[string]string{"X-FinalFM-Admin": "true"})
	}
	w := secureRequest(t, f.handler, cookie, "GET", "/v1/admin/insights/catalog", nil, 200, nil)
	var catalog []insights.Metric
	if err = json.Unmarshal(w.Body.Bytes(), &catalog); err != nil || len(catalog) != 41 || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal("catalog", w.Body.String(), err)
	}
	cost := .125
	for _, at := range []time.Time{from.Add(-time.Second), from, to.Add(-time.Second), to} {
		e := usage.Event{Operation: usage.Operation{StationID: "ai-tech", Provider: "fixture", Model: "fixture-model", Stage: "dialogue"}, At: at, Outcome: "response", ProviderReportedUSD: &cost}
		if err = f.server.Store.RecordUsage(context.Background(), e); err != nil {
			t.Fatal(err)
		}
	}
	if err = f.server.Store.RecordUsage(context.Background(), usage.Event{Operation: usage.Operation{StationID: f.station.ID, Provider: "PRIVATE_PROVIDER", Model: "PRIVATE_MODEL"}, At: from, Outcome: "error"}); err != nil {
		t.Fatal(err)
	}
	path := "/v1/admin/insights/metrics?ids=provider_attempts,spend_usd&station=ai-tech&compare=previous&" + window
	w = secureRequest(t, f.handler, cookie, "GET", path, nil, 200, nil)
	var metrics []insights.MetricResult
	if err = json.Unmarshal(w.Body.Bytes(), &metrics); err != nil || len(metrics) != 2 {
		t.Fatal(w.Body.String(), err)
	}
	if metrics[0].Value == nil || *metrics[0].Value != 2 || metrics[0].Numerator != 2 || metrics[0].Previous == nil || metrics[0].Previous.Numerator != 1 || len(metrics[0].Series) != 1 {
		t.Fatal("half-open or comparison boundary", w.Body.String())
	}
	if metrics[1].Value == nil || *metrics[1].Value != .25 || metrics[1].Unknown != 0 || metrics[1].Previous.Numerator != .125 {
		t.Fatal("known cost", w.Body.String())
	}
	w = secureRequest(t, f.handler, cookie, "GET", "/v1/admin/insights/metrics/provider_attempts/breakdown?by=provider&station=ai-tech&"+window, nil, 200, nil)
	var breakdown []insights.BreakdownRow
	if err = json.Unmarshal(w.Body.Bytes(), &breakdown); err != nil || len(breakdown) != 1 || breakdown[0].Key != "fixture" || breakdown[0].Count != 2 {
		t.Fatal("breakdown", w.Body.String(), err)
	}
	recordsPath := "/v1/admin/insights/metrics/provider_attempts/records?station=ai-tech&limit=1&" + window
	w = secureRequest(t, f.handler, cookie, "GET", recordsPath, nil, 200, nil)
	var first insights.RecordsPage
	if err = json.Unmarshal(w.Body.Bytes(), &first); err != nil || len(first.Records) != 1 || first.NextCursor == "" {
		t.Fatal("first page", w.Body.String(), err)
	}
	w = secureRequest(t, f.handler, cookie, "GET", recordsPath+"&cursor="+url.QueryEscape(first.NextCursor), nil, 200, nil)
	var second insights.RecordsPage
	if err = json.Unmarshal(w.Body.Bytes(), &second); err != nil || len(second.Records) != 1 || first.Records[0].ID == second.Records[0].ID || second.NextCursor != "" {
		t.Fatal("next page", w.Body.String(), err)
	}
	for _, m := range catalog {
		w = secureRequest(t, f.handler, cookie, "GET", "/v1/admin/insights/metrics/"+m.ID+"/records?"+window, nil, 200, nil)
		for _, secret := range []string{f.alice.AccountID, f.alice.ListenerID, f.bob.AccountID, f.bob.ListenerID, admin.AccountID, admin.ListenerID, f.station.ID, "PRIVATE_PROVIDER", "PRIVATE_MODEL", "UNPUBLISHED-GLOBAL-BODY", "input", "output", "password_hash"} {
			if secret != "" && strings.Contains(w.Body.String(), secret) {
				t.Fatal("record response leaked private identity/content", m.ID, secret, w.Body.String())
			}
		}
		if w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatal("cached records", m.ID)
		}
	}
	for _, suffix := range []string{
		"metrics?ids=unknown&" + window,
		"metrics?ids=provider_attempts,provider_attempts&" + window,
		"metrics?ids=&" + window,
		"metrics?compare=bad&" + window,
		"metrics?cohort=guessed&" + window,
		"metrics?extra=yes&" + window,
		"metrics?cohort=real&cohort=all&" + window,
		"metrics?" + insightRange(to, from),
		"metrics?" + insightRange(from, from.Add(401*24*time.Hour)),
		"metrics?from=bad&to=bad",
		"metrics/provider_attempts/breakdown?by=station&" + window,
		"metrics/unknown/records?" + window,
		"metrics/provider_attempts/records?limit=0&" + window,
		"metrics/provider_attempts/records?limit=101&" + window,
		"metrics/provider_attempts/records?limit=abc&" + window,
		"metrics/provider_attempts/records?cursor=invalid&" + window,
		"metrics/provider_attempts/records?by=provider&" + window,
		"metrics/provider_attempts/records?key=fixture&" + window,
		"catalog?unexpected=yes",
	} {
		w = secureRequest(t, f.handler, cookie, "GET", "/v1/admin/insights/"+suffix, nil, 400, nil)
		if w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatal("cached validation error", suffix)
		}
	}
	secureRequest(t, f.handler, cookie, "GET", "/v1/admin/insights/metrics?ids=provider_attempts&station="+f.station.ID+"&"+window, nil, 404, nil)
	// An explicitly empty station key is a valid breakdown key for standalone
	// activity. Omitting key is rejected above; an empty value must remain usable.
	secureRequest(t, f.handler, cookie, "GET", "/v1/admin/insights/metrics/listening_minutes/records?by=station&key=&"+window, nil, 200, nil)
	w = secureRequest(t, f.handler, cookie, "GET", "/v1/admin/insights/metrics?ids=provider_attempts&compare=none&"+window, nil, 200, nil)
	metrics = nil
	if err = json.Unmarshal(w.Body.Bytes(), &metrics); err != nil || len(metrics) != 1 || metrics[0].Previous != nil {
		t.Fatal("compare none", w.Body.String(), err)
	}
}
