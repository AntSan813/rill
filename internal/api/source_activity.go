package api

import (
	"net/http"
	"sort"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/store"
)

const (
	// Retain a month of stored items for the read-only card preview.
	sourceActivityWindow = 30 * 24 * time.Hour
	// A week smooths the card's approximate daily production rate.
	sourceRateWindow = 7 * 24 * time.Hour
	// Five recent headlines keep the preview short on phones.
	sourceRecentItems = 5
	// Coarse RFC3339 filtering needs one second of slack at fractional boundaries.
	sourceActivityPrefilterSlack = time.Second
)

type sourceHealthSummary struct {
	State       string    `json:"state"`
	LastSuccess time.Time `json:"last_success,omitzero"`
	Failure     string    `json:"failure,omitempty"`
}

type cardConnection struct {
	connectionHealth
	Error string
}

type sourceRecentItem struct {
	Title       string    `json:"title"`
	URL         string    `json:"url"`
	PublishedAt time.Time `json:"published_at"`
}

type sourceActivity struct {
	SourceID string              `json:"source_id"`
	Health   sourceHealthSummary `json:"health"`
	Items7D  int                 `json:"items_7d"`
	LatestAt time.Time           `json:"latest_at,omitzero"`
	Recent   []sourceRecentItem  `json:"recent"`
}

// activeSourceConnection matches the scheduled acquisition rule: both the
// connection and its topic must be enabled before the source can be checked.
func activeSourceConnection(value domain.Connection, enabledTopics map[string]bool) bool {
	return value.Enabled && enabledTopics[value.TopicID]
}

func sourceCardHealth(source domain.Source, connections []cardConnection, showFailure bool) sourceHealthSummary {
	result := sourceHealthSummary{State: "waiting"}
	var latest *cardConnection
	checking, healthy := false, false
	for i := range connections {
		value := &connections[i]
		if value.LastSuccess.After(result.LastSuccess) {
			result.LastSuccess = value.LastSuccess
		}
		if latest == nil || value.LastAttempt.After(latest.LastAttempt) {
			latest = value
		}
		checking = checking || value.State == "checking"
		healthy = healthy || value.State == "healthy" || value.State == "overdue"
	}
	switch {
	case !source.Enabled:
		result.State = "paused"
	case len(connections) == 0:
		result.State = "needs_topic"
	case checking:
		result.State = "checking"
	case latest.State == "unavailable":
		result.State = "failing"
		if showFailure {
			result.Failure = latest.Error
		}
	case healthy:
		result.State = "healthy"
	}
	return result
}

func summarizeSourceItems(items []store.SourceItem, now time.Time) map[string]sourceActivity {
	// Sort a copy so the pure summarizer accepts any order without changing input.
	ordered := append([]store.SourceItem(nil), items...)
	sort.SliceStable(ordered, func(i, j int) bool {
		return ordered[i].PublishedAt.After(ordered[j].PublishedAt)
	})
	result := map[string]sourceActivity{}
	activitySince, rateSince := now.Add(-sourceActivityWindow), now.Add(-sourceRateWindow)
	for _, item := range ordered {
		if item.PublishedAt.Before(activitySince) {
			continue
		}
		value := result[item.SourceID]
		value.SourceID = item.SourceID
		if !item.PublishedAt.Before(rateSince) {
			value.Items7D++
		}
		if value.LatestAt.IsZero() {
			value.LatestAt = item.PublishedAt
		}
		if len(value.Recent) < sourceRecentItems {
			value.Recent = append(value.Recent, sourceRecentItem{Title: item.Title, URL: item.URL, PublishedAt: item.PublishedAt})
		}
		result[item.SourceID] = value
	}
	return result
}

func (s *Server) sourceActivity(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.listenerActor(w, r)
	if !ok || !s.requirePlan(w, r, plans.CreateSources) {
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	sources, err := s.Store.Sources(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	sources = accountSources(sources, actor, requestActor(r))
	topics, err := s.Store.Topics(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	connections, err := s.Store.Connections(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	enabledTopics := map[string]bool{}
	for _, topic := range topics {
		enabledTopics[topic.ID] = topic.Enabled
	}
	bySource := map[string][]domain.Connection{}
	for _, value := range connections {
		if activeSourceConnection(value, enabledTopics) {
			bySource[value.SourceID] = append(bySource[value.SourceID], value)
		}
	}
	sourceIDs := make([]string, 0, len(sources))
	selected := []domain.Connection{}
	for _, source := range sources {
		sourceIDs = append(sourceIDs, source.ID)
		selected = append(selected, bySource[source.ID]...)
	}
	runs, err := s.Store.LatestConnectionFetches(r.Context(), selected)
	if err != nil {
		s.fail(w, err)
		return
	}
	now := s.now()
	items, err := s.Store.SourceItemsSince(r.Context(), sourceIDs, now.Add(-sourceActivityWindow-sourceActivityPrefilterSlack))
	if err != nil {
		s.fail(w, err)
		return
	}
	summaries := summarizeSourceItems(items, now)
	values := make([]sourceActivity, 0, len(sources))
	for _, source := range sources {
		health := []cardConnection{}
		for _, connection := range bySource[source.ID] {
			run := runs[store.ConnectionKey{SourceID: connection.SourceID, TopicID: connection.TopicID}]
			value := sourceConnectionHealth(source, connection, run, now)
			health = append(health, cardConnection{connectionHealth: value, Error: connection.Error})
		}
		value := summaries[source.ID]
		value.SourceID = source.ID
		value.Health = sourceCardHealth(source, health, s.canSeeSourceFetchDetail(r, source))
		if value.Recent == nil {
			value.Recent = []sourceRecentItem{}
		}
		values = append(values, value)
	}
	writeJSON(w, http.StatusOK, struct {
		Sources []sourceActivity `json:"sources"`
	}{values})
}
