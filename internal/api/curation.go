package api

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strings"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/store"
)

func (s *Server) updateCuration(w http.ResponseWriter, r *http.Request) {
	producer, ok := s.requestChannel(w, r, r.PathValue("id"), true)
	if !ok {
		return
	}
	if !s.requirePlan(w, r, plans.CreateStations) {
		return
	}
	var body struct {
		SettingsVersion int                     `json:"settings_version"`
		Labels          []string                `json:"labels"`
		TopicIDs        *[]string               `json:"topic_ids"`
		SourceIDs       *[]string               `json:"source_ids"`
		Curation        domain.CurationSettings `json:"curation"`
	}
	if !decode(w, r, &body) {
		return
	}
	labels := domain.Unique(body.Labels)
	var topicIDs []string
	originalOnly := producer.SnapshotChannel().SourceMode == domain.SourcesOriginalOnly
	if originalOnly {
		if len(body.Labels) > 0 || body.TopicIDs != nil && len(*body.TopicIDs) > 0 || body.SourceIDs != nil && len(*body.SourceIDs) > 0 {
			apiError(w, 400, "invalid_curation", "Original-only stations keep empty source and topic selections.")
			return
		}
		labels, topicIDs = []string{}, []string{}
	} else if body.TopicIDs != nil {
		var err error
		topicIDs = append([]string{}, (*body.TopicIDs)...)
		labels, err = s.stationTopics(r.Context(), topicIDs)
		if err != nil {
			apiError(w, 400, "invalid_curation", err.Error())
			return
		}
	} else {
		known := map[string]bool{}
		for _, label := range domain.DefaultChannel().Labels {
			known[label] = true
		}
		if s.DynamicSources {
			topics, err := s.Store.Topics(r.Context())
			if err != nil {
				s.fail(w, err)
				return
			}
			known = map[string]bool{}
			for _, topic := range topics {
				if topic.Enabled {
					known[topic.Name] = true
				}
			}
		}
		if len(labels) == 0 || len(labels) > len(known) || len(labels) != len(body.Labels) {
			apiError(w, 400, "invalid_curation", "Choose at least one topic, without duplicates.")
			return
		}
		for _, label := range labels {
			if !known[label] {
				apiError(w, 400, "invalid_curation", "Choose an available topic.")
				return
			}
		}
		if s.DynamicSources {
			var err error
			topicIDs, err = s.Store.ChannelTopicIDs(r.Context(), labels)
			if err != nil {
				s.catalogError(w, err)
				return
			}
		}
	}
	if body.SourceIDs != nil {
		if err := s.stationSources(r.Context(), producer.SnapshotChannel().OwnerID, *body.SourceIDs); err != nil {
			apiError(w, 400, "invalid_curation", err.Error())
			return
		}
	}
	policy := body.Curation.NormalizedPresentation()
	if !policy.Valid() || !policy.ValidPresentationForWrite() {
		apiError(w, 400, "invalid_curation", "Choose 1–15 queued stories, a window of 1–336 hours, a segment limit of 60–600 seconds, a long-form limit of 60–900 seconds, balanced or priority selection, supported formats without duplicates, and Auto, Brief, Standard or Deep depth.")
		return
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	channel := producer.SnapshotChannel()
	if body.SettingsVersion < 1 || body.SettingsVersion != channel.SettingsVersion {
		apiError(w, 409, "settings_changed", "Station settings changed in another window. Reload the saved settings before saving.")
		return
	}
	if policy.NarratorHostID != "" {
		known := false
		for _, host := range channel.Hosts {
			known = known || host.ID == policy.NarratorHostID
		}
		if !known {
			apiError(w, 400, "invalid_curation", "Choose a narrator from this station's hosts.")
			return
		}
	}
	selectedChannel := channel
	if body.SourceIDs != nil {
		selectedChannel.SourceIDs = append([]string{}, (*body.SourceIDs)...)
	}
	knownPublishers, err := s.stationPublishers(r.Context(), selectedChannel)
	if err != nil {
		s.fail(w, err)
		return
	}
	for i, source := range policy.Sources {
		name, ok := knownPublishers[strings.ToLower(strings.TrimSpace(source.Publisher))]
		if !ok {
			apiError(w, 400, "invalid_curation", "Choose a publisher from this station's reporting.")
			return
		}
		policy.Sources[i].Publisher = name
	}
	sort.Slice(policy.Sources, func(i, j int) bool { return policy.Sources[i].Publisher < policy.Sources[j].Publisher })
	sourceIDs := channel.SourceIDs
	if body.SourceIDs != nil {
		sourceIDs = append([]string{}, (*body.SourceIDs)...)
	}
	if topicIDs == nil {
		topicIDs = channel.TopicIDs
	}
	savedPolicy := channel.CurationSettings()
	if channel.Curation != nil {
		savedPolicy = channel.Curation.NormalizedPresentation()
	}
	if domain.JSONHash(channel.Labels) == domain.JSONHash(labels) && domain.JSONHash(channel.TopicIDs) == domain.JSONHash(topicIDs) && domain.JSONHash(channel.SourceIDs) == domain.JSONHash(sourceIDs) && domain.JSONHash(savedPolicy) == domain.JSONHash(policy) {
		s.writeChannel(w, r, 200, channel)
		return
	}
	channel.Labels, channel.Curation = labels, &policy
	channel.SourceIDs, channel.TopicIDs = sourceIDs, topicIDs
	channel.UpdatedAt = s.now()
	channel, err = s.Store.SaveChannel(r.Context(), channel, body.SettingsVersion)
	if errors.Is(err, store.ErrConflict) {
		apiError(w, 409, "settings_changed", "Station settings changed in another window. Reload the saved settings before saving.")
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	producer.SetChannel(channel)
	s.writeChannel(w, r, 200, channel)
}

func (s *Server) curationPublishers(ctx context.Context) (map[string]string, error) {
	known := map[string]string{}
	for _, feed := range s.Feeds {
		known[strings.ToLower(strings.TrimSpace(feed.Name))] = feed.Name
	}
	if s.DynamicSources {
		sources, err := s.Store.Sources(ctx)
		if err != nil {
			return nil, err
		}
		for _, source := range sources {
			known[strings.ToLower(strings.TrimSpace(source.Name))] = source.Name
		}
	}
	stories, err := s.Store.Stories(ctx)
	if err != nil {
		return nil, err
	}
	for _, story := range stories {
		for _, source := range story.Sources {
			known[strings.ToLower(strings.TrimSpace(source.Publisher))] = source.Publisher
		}
	}
	return known, nil
}

func (s *Server) curationPreview(w http.ResponseWriter, r *http.Request) {
	producer, ok := s.requestChannel(w, r, r.PathValue("id"), s.Auth != nil)
	if !ok {
		return
	}
	if producer.SnapshotChannel().ManualPublication() {
		if _, ok := s.requestChannel(w, r, r.PathValue("id"), true); !ok {
			return
		}
	}
	preview, err := producer.Preview(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	known, err := s.stationPublishers(r.Context(), producer.SnapshotChannel())
	if err != nil {
		s.fail(w, err)
		return
	}
	preview.Publishers = []string{}
	for _, name := range known {
		preview.Publishers = append(preview.Publishers, name)
	}
	sort.Strings(preview.Publishers)
	writeJSON(w, 200, preview)
}
