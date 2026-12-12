package api

import (
	"errors"
	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/store"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// Admin is an explicit local-prototype mode, not an authorization boundary.
// Uses a header toggle; authentication is required before public use.
func (s *Server) sources(w http.ResponseWriter, r *http.Request) {
	if !s.DynamicSources {
		if s.Auth != nil && !localAdmin(r) {
			writeJSON(w, 200, s.staticSourceTemplates())
			return
		}
		writeJSON(w, 200, s.Feeds)
		return
	}
	values, err := s.Store.Sources(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, 200, s.visibleSources(values, r))
}
func (s *Server) topics(w http.ResponseWriter, r *http.Request) {
	values, err := s.Store.Topics(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, 200, values)
}
func (s *Server) catalogError(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrSourceLimit) {
		apiError(w, 400, "source_limit", fmt.Sprintf("Keep at most %d active sources. Pause a source before adding another.", domain.OwnedSourceLimit))
	} else if errors.Is(err, store.ErrConflict) {
		apiError(w, 409, "settings_changed", "Configuration changed in another window. Reload before saving.")
	} else if errors.Is(err, store.ErrNotFound) {
		s.fail(w, err)
	} else {
		apiError(w, 400, "invalid_configuration", err.Error())
	}
}
func (s *Server) saveSource(w http.ResponseWriter, r *http.Request) {
	var input struct {
		domain.Source
		Publisher *string `json:"publisher"`
	}
	if !decode(w, r, &input) {
		return
	}
	body := input.Source
	if input.Publisher != nil {
		body.Publisher = *input.Publisher
	}
	actor, ok := s.listenerActor(w, r)
	if !ok {
		return
	}
	if auth.IsOperator(r.Context()) {
		actor = ""
	}
	catalogRoute := strings.HasPrefix(r.URL.Path, "/v1/admin/") || auth.IsOperator(r.Context())
	operator := localAdmin(r) || s.Auth == nil && catalogRoute
	if r.Method == http.MethodPost {
		if body.Version != 0 || body.ID != "" {
			apiError(w, 400, "invalid_configuration", "A new source has no ID or version yet")
			return
		}
		body.OwnerID = ""
		if !catalogRoute {
			if actor == "" {
				apiError(w, 400, "listener_required", "Provide a listener identity to create your source.")
				return
			}
			body.OwnerID = actor
		}
	} else {
		body.ID = r.PathValue("id")
		live, err := s.Store.Source(r.Context(), body.ID)
		if err != nil || !domain.SourceVisible(live, actor) {
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				s.fail(w, err)
			} else {
				s.fail(w, store.ErrNotFound)
			}
			return
		}
		if !domain.SourceEditable(live, actor, operator) {
			apiError(w, 403, "operator_required", "Only an administrator can edit the source catalog.")
			return
		}
		if body.Kind != live.Kind {
			apiError(w, 400, "invalid_configuration", "A source's kind cannot be changed. Add a new source instead.")
			return
		}
		body.OwnerID = live.OwnerID
		if input.Publisher == nil {
			body.Publisher = live.Publisher
		}
		if body.Version < 1 {
			apiError(w, 400, "invalid_configuration", "Supply the saved source version")
			return
		}
	}
	if body.OwnerID != "" && body.Access != "public" {
		apiError(w, 400, "invalid_configuration", "Your source must be available without a login or paid access credentials.")
		return
	}
	if body.OwnerID != "" && !s.requirePlan(w, r, plans.CreateSources) {
		return
	}
	value, err := s.saveSourceConfiguration(r.Context(), body)
	if err != nil {
		s.catalogError(w, err)
		return
	}
	s.wakeNews()
	writeJSON(w, 200, s.sourceView(value, r))
}
func (s *Server) saveTopic(w http.ResponseWriter, r *http.Request) {
	var body domain.Topic
	if !decode(w, r, &body) {
		return
	}
	if r.Method == http.MethodPost {
		if body.Version != 0 || body.ID != "" {
			apiError(w, 400, "invalid_configuration", "A new topic has no ID or version yet")
			return
		}
	} else {
		body.ID = r.PathValue("id")
		if body.Version < 1 {
			apiError(w, 400, "invalid_configuration", "Supply the saved topic version")
			return
		}
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	value, err := s.Store.SaveTopic(r.Context(), body, body.Version, s.now())
	if err != nil {
		s.catalogError(w, err)
		return
	}
	// Keep every station's human-readable topic names in sync with stable IDs.
	all, err := s.Store.Topics(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	channels, err := s.Store.Channels(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	for _, channel := range channels {
		labels := []string{}
		for _, id := range channel.TopicIDs {
			for _, topic := range all {
				if topic.ID == id {
					labels = append(labels, topic.Name)
					break
				}
			}
		}
		if len(channel.TopicIDs) > 0 && domain.JSONHash(labels) != domain.JSONHash(channel.Labels) {
			channel.Labels, channel.UpdatedAt = labels, s.now()
			channel, err = s.Store.SaveChannel(r.Context(), channel, channel.SettingsVersion)
			if err != nil {
				s.fail(w, err)
				return
			}
			producer, err := s.channelProducer(r.Context(), channel.ID)
			if err != nil {
				s.fail(w, err)
				return
			}
			producer.SetChannel(channel)
		}
	}
	s.wakeNews()
	writeJSON(w, 200, value)
}
func (s *Server) saveConnection(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.listenerActor(w, r)
	if !ok {
		return
	}
	if auth.IsOperator(r.Context()) {
		actor = ""
	}
	operator := localAdmin(r) || s.Auth == nil && strings.HasPrefix(r.URL.Path, "/v1/admin/")
	source, err := s.Store.Source(r.Context(), r.PathValue("source"))
	if err != nil || !domain.SourceVisible(source, actor) {
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			s.fail(w, err)
		} else {
			s.fail(w, store.ErrNotFound)
		}
		return
	}
	if !domain.SourceEditable(source, actor, operator) {
		apiError(w, 403, "operator_required", "Only an administrator can edit catalog source connections.")
		return
	}
	if source.OwnerID != "" && !s.requirePlan(w, r, plans.CreateSources) {
		return
	}
	var body struct {
		Version         int  `json:"version"`
		IntervalMinutes int  `json:"interval_minutes"`
		Enabled         bool `json:"enabled"`
	}
	if !decode(w, r, &body) {
		return
	}
	value, err := s.Store.SaveConnection(r.Context(), domain.Connection{TopicID: r.PathValue("topic"), SourceID: r.PathValue("source"), IntervalMinutes: body.IntervalMinutes, Enabled: body.Enabled}, body.Version, s.now())
	if err != nil {
		s.catalogError(w, err)
		return
	}
	s.wakeNews()
	writeJSON(w, 200, value)
}

// foreignMaterial is what other listeners' own feeds configured and acquired.
// Administrators see the shared catalog's pipeline, never another listener's.
type foreignMaterial struct {
	sources, stories map[string]bool
	fetches          map[int64]bool
}

func foreignTo(actor string, sources []domain.Source, fetches []domain.FetchRun, stories []domain.Story) foreignMaterial {
	value := foreignMaterial{sources: map[string]bool{}, stories: map[string]bool{}, fetches: map[int64]bool{}}
	for _, source := range sources {
		value.sources[source.ID] = !domain.SourceVisible(source, actor)
	}
	for _, fetch := range fetches {
		value.fetches[fetch.ID] = value.sources[fetch.SourceID] || !domain.AcquisitionScopeUsable(fetch.SourceSnapshot.OwnerID, actor)
	}
	for _, story := range stories {
		value.stories[story.ID] = !domain.AcquisitionScopeUsable(story.AcquisitionScope, actor)
	}
	return value
}

func (value foreignMaterial) event(event domain.PipelineEvent) bool {
	return value.sources[event.SourceID] || value.fetches[event.FetchID] || value.stories[event.StoryID]
}

func keep[T any](values []T, hidden func(T) bool) []T {
	kept := []T{}
	for _, value := range values {
		if !hidden(value) {
			kept = append(kept, value)
		}
	}
	return kept
}

func (s *Server) pipeline(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	channelID := r.URL.Query().Get("channel_id")
	if channelID == "" {
		channelID = s.Producer.SnapshotChannel().ID
	}
	_, ok := s.requestChannel(w, r, channelID, false)
	if !ok {
		return
	}
	sources, err := s.Store.Sources(ctx)
	if err != nil {
		s.fail(w, err)
		return
	}
	topics, err := s.Store.Topics(ctx)
	if err != nil {
		s.fail(w, err)
		return
	}
	connections, err := s.Store.Connections(ctx)
	if err != nil {
		s.fail(w, err)
		return
	}
	fetches, err := s.Store.Fetches(ctx)
	if err != nil {
		s.fail(w, err)
		return
	}
	events, err := s.Store.Events(ctx, r.URL.Query().Get("story"), r.URL.Query().Get("source"), 100)
	if err != nil {
		s.fail(w, err)
		return
	}
	counts, err := s.Store.PipelineCounts(ctx)
	if err != nil {
		s.fail(w, err)
		return
	}
	editions, err := s.Store.Editions(ctx, channelID)
	if err != nil {
		s.fail(w, err)
		return
	}
	active, err := s.Store.LatestShow(ctx, channelID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.fail(w, err)
		return
	}
	var current *domain.Show
	if err == nil {
		current = &active
	}
	stories, err := s.Store.Stories(ctx)
	if err != nil {
		s.fail(w, err)
		return
	}
	foreign := foreignTo(requestActor(r), sources, fetches, stories)
	// Retired matching fallbacks leave immutable events but no active list row.
	// Resolve those identities before applying the same acquisition-scope guard.
	for _, event := range events {
		if event.StoryID == "" {
			continue
		}
		if _, known := foreign.stories[event.StoryID]; known {
			continue
		}
		story, lookupErr := s.Store.Story(ctx, event.StoryID)
		if lookupErr == nil {
			foreign.stories[story.ID] = !domain.AcquisitionScopeUsable(story.AcquisitionScope, requestActor(r))
		}
		if lookupErr != nil && !errors.Is(lookupErr, store.ErrNotFound) {
			s.fail(w, lookupErr)
			return
		}
	}
	sources = keep(sources, func(value domain.Source) bool { return foreign.sources[value.ID] })
	connections = keep(connections, func(value domain.Connection) bool { return foreign.sources[value.SourceID] })
	fetches = keep(fetches, func(value domain.FetchRun) bool { return foreign.fetches[value.ID] })
	events = keep(events, foreign.event)
	events, err = s.Store.VisiblePipelineEvents(ctx, events, requestActor(r))
	if err != nil {
		s.fail(w, err)
		return
	}
	// Stop is persisted independently of the acquisition worker's state. Reading
	// it must not try production just to discover that admission is stopped.
	stopped := false
	if s.Production != nil {
		policy, err := s.Store.ProductionPolicy(ctx)
		if err != nil {
			s.fail(w, err)
			return
		}
		stopped = policy.Stopped
	}
	news := s.NewsStatus()
	news = s.listenerNewsStatus(r, news)
	writeJSON(w, 200, map[string]any{"at": s.now(), "sources": sources, "topics": topics, "connections": connections, "fetches": fetches, "events": events, "counts": counts, "editions": editions, "active_show_id": active.ID, "current_edition": current, "news": news, "production_stopped": stopped})
}
func (s *Server) fetchDetail(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		apiError(w, 400, "invalid_id", "Use a valid fetch ID")
		return
	}
	value, err := s.Store.Fetch(r.Context(), id)
	if err == nil && !domain.AcquisitionScopeUsable(value.Run.SourceSnapshot.OwnerID, requestActor(r)) {
		err = store.ErrNotFound
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, 200, value)
}
func (s *Server) reportDetail(w http.ResponseWriter, r *http.Request) {
	value, err := s.Store.Report(r.Context(), r.PathValue("id"))
	if err == nil && !domain.AcquisitionScopeUsable(value.Report.AcquisitionScope, requestActor(r)) {
		err = store.ErrNotFound
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	value.Sources = keep(value.Sources, func(source domain.Source) bool { return !domain.SourceVisible(source, requestActor(r)) })
	writeJSON(w, 200, value)
}
