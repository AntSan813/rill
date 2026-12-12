package feeds

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

func TestArticleCaptureJSONLDRepeatedTypesCompletesWithinWindow(t *testing.T) {
	// The review's 812,072-byte shape: 30,000 repeated Article types and one
	// large body. Each entity must extract its body once, regardless of types.
	prefix := `<script type="application/ld+json">{"@type":[` + strings.Repeat(`"Article",`, 29999) + `"Article"],"articleBody":"`
	suffix := `"}</script>`
	document := prefix + strings.Repeat("a", 812072-len(prefix)-len(suffix)) + suffix
	if len(document) != 812072 {
		t.Fatal("pathological fixture changed size", len(document))
	}
	client := Client{ArticleLimits: FullerEvidenceLimits{HostInterval: time.Nanosecond, RefreshTimeout: 5 * time.Second}, HTTP: &http.Client{Transport: articleRoundTrip(func(r *http.Request) (*http.Response, error) {
		return articleResponse(r, document, "text/html; charset=utf-8"), nil
	})}}
	done := make(chan *domain.FullerEvidence, 1)
	started := time.Now()
	go func() {
		done <- client.EnrichReports(context.Background(), permittedSource(), []domain.Article{feedReport()}, nil)[0].FullerEvidence
	}()
	select {
	case value := <-done:
		if value.Status != "acquired" || value.Extractor != "html-jsonld-v1" || !value.Truncated {
			t.Fatalf("bounded JSON-LD failed to retain article text: status=%s failure=%s extractor=%s", value.Status, value.FailureCode, value.Extractor)
		}
		t.Logf("812,072 bytes and 30,000 repeated types completed in %s", time.Since(started))
	// The guard is against pathological (super-linear) processing, which takes
	// minutes; a generous window keeps this stable when CI shares a loaded host.
	case <-time.After(10 * time.Second):
		t.Fatal("JSON-LD processing exceeded the 5 s capture window and 10 s completion bound")
	}
}

type cancelAtEOF struct {
	io.Reader
	cancel context.CancelFunc
}

func (body cancelAtEOF) Read(data []byte) (int, error) {
	n, err := body.Reader.Read(data)
	if err == io.EOF {
		body.cancel()
	}
	return n, err
}

func TestArticleCaptureJSONLDHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	document := `<script type="application/ld+json">{"@type":"Article","articleBody":"` + articleFixtureText + `"}</script>`
	client := Client{ArticleLimits: FullerEvidenceLimits{HostInterval: time.Nanosecond}, HTTP: &http.Client{Transport: articleRoundTrip(func(r *http.Request) (*http.Response, error) {
		response := articleResponse(r, "", "text/html")
		response.Body = io.NopCloser(cancelAtEOF{Reader: strings.NewReader(document), cancel: cancel})
		return response, nil
	})}}
	source, report := permittedSource(), feedReport()
	source.FullerEvidence.AllowedHosts = []string{"cancel.example"}
	report.URL = "https://cancel.example/article"
	value := client.EnrichReports(ctx, source, []domain.Article{report}, nil)[0].FullerEvidence
	if value.Status == "acquired" {
		t.Fatal("canceled extraction published successful JSON-LD evidence")
	}
}

func TestArticleCaptureJSONLDWorkBudgets(t *testing.T) {
	article := `{"@type":"Article","articleBody":"` + articleFixtureText + `"}`
	script := func(value string) string { return `<script type="application/ld+json">` + value + `</script>` }
	deep := article
	for range 20 {
		deep = `{"mainEntity":` + deep + `}`
	}
	for _, fixture := range []struct {
		name, document, want string
	}{
		{"small-control", script(article), articleFixtureText},
		{"depth", script(deep), ""},
		{"entities", script("[" + strings.Repeat(`{"@type":"Product"},`, 600) + article + "]"), ""},
		{"candidates", script("[" + strings.Repeat(`{"@type":"Article","articleBody":"short"},`, 4) + article + "]"), "short"},
		{"total-input", strings.Repeat(" ", 1<<20) + script(article), ""},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			value, err := extractJSONLD(context.Background(), []byte(fixture.document))
			if err != nil || value.Body != fixture.want || value.Paywall {
				t.Fatalf("JSON-LD exceeded its work budget or lost the small control: text=%q paywall=%v err=%v", value.Body, value.Paywall, err)
			}
		})
	}
}
