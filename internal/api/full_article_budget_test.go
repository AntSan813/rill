package api_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
	"github.com/AntSan813/rill/internal/providers"
)

func TestFullArticleRefreshDoesNotHoldFeedSlotsDuringCapture(t *testing.T) {
	s, h := setup(t, providers.DisabledSpeech{})
	s.DynamicSources = true
	ctx := context.Background()
	topic, err := s.Store.SaveTopic(ctx, domain.Topic{Name: "Capture budget fixtures", Enabled: true}, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 5 {
		host := fmt.Sprintf("budget-%d.example", i)
		source := saveArticleSource(t, s.Store, host, host, "", "public", &domain.FullerEvidencePolicy{Enabled: true, AllowedHosts: []string{host}})
		if _, err = s.Store.SaveConnection(ctx, domain.Connection{SourceID: source.ID, TopicID: topic.ID, Enabled: true, IntervalMinutes: 15}, 0, now); err != nil {
			t.Fatal(err)
		}
	}
	feedsSeen, release := make(chan struct{}, 5), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	publisher := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/rss" {
			w.Header().Set("Content-Type", "application/rss+xml")
			_, _ = fmt.Fprintf(w, `<rss><channel><item><title>Fictional AI article</title><link>https://%s/article</link><description>A short feed summary.</description><pubDate>%s</pubDate></item></channel></rss>`, r.Host, now.Add(-time.Hour).Format(time.RFC1123Z))
			feedsSeen <- struct{}{}
			return
		}
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<article>"+strings.Repeat("Additional fictional article reporting. ", 20)+"</article>")
	}))
	defer publisher.Close()
	local, _ := url.Parse(publisher.URL)
	s.FeedClient = feeds.Client{ArticleLimits: feeds.FullerEvidenceLimits{HostInterval: time.Nanosecond}, HTTP: &http.Client{Transport: articlePublisherTransport(func(r *http.Request) (*http.Response, error) {
		mapped := r.Clone(r.Context())
		mapped.Host = r.URL.Hostname()
		mapped.URL.Scheme, mapped.URL.Host = local.Scheme, local.Host
		response, err := publisher.Client().Transport.RoundTrip(mapped)
		if response != nil {
			response.Request = r
		}
		return response, err
	})}}
	done := make(chan *httptest.ResponseRecorder, 1)
	requestCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	go func() {
		r := httptest.NewRequest("POST", "http://127.0.0.1:8768/v1/sources/refresh", strings.NewReader("{}"))
		r = r.WithContext(requestCtx)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		done <- w
	}()
	for range 5 {
		select {
		case <-feedsSeen:
		case <-time.After(2 * time.Second):
			unblock()
			<-done
			t.Fatal("article waits starved a later source's feed slot")
		}
	}
	unblock()
	result := <-done
	if result.Code != 200 {
		t.Fatal("capture refresh did not complete", result.Code, result.Body.String())
	}
	sources, err := s.Store.Stories(ctx)
	if err != nil || len(sources) != 5 {
		t.Fatal("not all enabled sources reached import", len(sources), err)
	}
	for _, story := range sources {
		if len(story.Sources) != 1 || story.Sources[0].FullerEvidence == nil || story.Sources[0].FullerEvidence.Status != "acquired" {
			t.Fatal("a source did not acquire its newest report", story)
		}
	}
}
