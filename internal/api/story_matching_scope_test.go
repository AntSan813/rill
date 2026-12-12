package api_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/testutil"
)

type scopeRetryWriter struct {
	calls int
}

func (*scopeRetryWriter) Info() providers.Info {
	return providers.Info{Name: "fictional", Model: "scope-fixture", Mode: "generated"}
}
func (w *scopeRetryWriter) GenerateJSON(context.Context, providers.JSONRequest) (json.RawMessage, error) {
	w.calls++
	if w.calls == 1 {
		return nil, &providers.RequestError{Status: 503, Transient: true}
	}
	return testutil.MatchAnswer(1, 0, .96), nil
}

func TestStoryMatchingWaitingAndRetiredEventsPreserveOwnerScope(t *testing.T) {
	f := invitedFixture(t)
	ctx := context.Background()
	source := ownedSource(t, f, f.aliceCookie, "Private matching wire", "https://private-matching.example/rss")
	connection := sourceResearchConnection(t, f, f.aliceCookie, source)
	manualSourceStation(t, f, f.aliceCookie, source, connection)
	first := domain.Article{URL: "https://private-matching.example/first", Publisher: source.Name, Title: "University Nighthawk robotic surgery research release", Excerpt: "Atlas launches Nighthawk robotic surgery research simulator", PublishedAt: now.Add(-time.Hour)}
	second := domain.Article{URL: "https://private-matching.example/second", Publisher: source.Name, Title: "Research review: Nighthawk robot simulator arrives", Excerpt: first.Excerpt, PublishedAt: now.Add(-30 * time.Minute)}
	if _, err := f.server.Store.ImportSource(ctx, source, []domain.Connection{connection}, []domain.Article{first}, 0, now); err != nil {
		t.Fatal(err)
	}
	stories, _ := f.server.Store.Stories(ctx)
	target := ""
	for _, story := range stories {
		if story.AcquisitionScope == source.OwnerID {
			target = story.ID
		}
	}
	if target == "" {
		t.Fatal("private matching fixture has no first story")
	}
	writer := &scopeRetryWriter{}
	f.server.Store.SetStoryMatcher(editorial.NewStoryMatcher(f.server.Store, func(context.Context) providers.TextProvider { return writer }, nil), domain.DefaultChannel().ID)
	if _, err := f.server.Store.ImportSource(ctx, source, []domain.Connection{connection}, []domain.Article{second}, 0, now); err != nil {
		t.Fatal(err)
	}
	events, _ := f.server.Store.Events(ctx, "", "", 200)
	waiting := false
	for _, event := range events {
		if event.Kind == "story_match_waiting" {
			waiting = true
			if event.SourceID != source.ID {
				t.Fatal("waiting event lost source scope", event)
			}
		}
	}
	if !waiting {
		t.Fatal("missing waiting event")
	}
	stories, _ = f.server.Store.Stories(ctx)
	retired := ""
	for _, story := range stories {
		if story.AcquisitionScope == source.OwnerID && story.ID != target {
			retired = story.ID
		}
	}
	if retired == "" {
		t.Fatal("fixture did not create a fallback")
	}
	operator := auth.Account{Principal: auth.Principal{AccountID: "matching-admin", ListenerID: "matching-admin-listener", Handle: "matching-admin", Role: "admin"}, Active: true, BaseTier: plans.Free, CreatedAt: now}
	if err := f.server.Store.CreateAccount(ctx, operator); err != nil {
		t.Fatal(err)
	}
	admin := loginCookie(t, f.server, f.handler, operator)
	checkPrivate := func() {
		t.Helper()
		response := secureRequest(t, f.handler, admin, "GET", "/v1/admin/pipeline", nil, 200, nil).Body.String()
		for _, sentinel := range []string{source.ID, retired, target, second.Title} {
			if strings.Contains(response, sentinel) {
				t.Fatal("pipeline exposed other owner's matching work", sentinel, response)
			}
		}
	}
	checkPrivate()
	if _, err := f.server.Store.ImportSource(ctx, source, []domain.Connection{connection}, []domain.Article{first}, 0, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	old, err := f.server.Store.Story(ctx, retired)
	if err != nil || old.MergedIntoStoryID != target {
		t.Fatal("fixture did not retire fallback", old, err)
	}
	checkPrivate()
}
