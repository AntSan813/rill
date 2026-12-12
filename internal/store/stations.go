package store

import (
	"context"
	"sort"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

// ScopeStories limits new editorial evidence to reports acquired through a
// station's selected reusable connectors. Published snapshots are never edited.
func (s *Store) ScopeStories(ctx context.Context, channel domain.Channel, values []domain.Story) ([]domain.Story, error) {
	if channel.AgentSessionStation() {
		return s.ScopeAgentStories(ctx, channel, values, time.Now().UTC())
	}
	return scopeStories(ctx, s.db, channel, values)
}

func scopeStories(ctx context.Context, q querier, channel domain.Channel, values []domain.Story) ([]domain.Story, error) {
	shared := []domain.Story{}
	for _, story := range values {
		if domain.ReportingUsable(story, channel.OwnerID) {
			shared = append(shared, story)
		}
	}
	values = shared
	if channel.SourceMode == domain.SourcesOriginalOnly {
		return []domain.Story{}, nil
	}
	result := []domain.Story{}
	if channel.SourceIDs != nil && len(channel.SourceIDs) == 0 {
		return result, nil
	}
	sources, err := many[domain.Source](ctx, q, "SELECT data FROM sources")
	if err != nil {
		return nil, err
	}
	selectedSources := map[string]bool{}
	captureSources := map[string]domain.Source{}
	for _, source := range sources {
		if !domain.SourceUsable(source, channel.OwnerID) {
			continue
		}
		captureSources[source.ID] = source
		if channel.SourceIDs == nil {
			selectedSources[source.ID] = true
			continue
		}
		for _, id := range channel.SourceIDs {
			if source.ID == id {
				selectedSources[id] = true
			}
		}
	}
	topics, err := many[domain.Topic](ctx, q, "SELECT data FROM topics")
	if err != nil {
		return nil, err
	}
	selectedTopics := map[string]string{}
	for _, topic := range topics {
		if len(channel.TopicIDs) == 0 && topic.Enabled {
			selectedTopics[topic.ID] = topic.Name
			continue
		}
		for _, id := range channel.TopicIDs {
			if topic.ID == id && topic.Enabled {
				selectedTopics[id] = topic.Name
			}
		}
	}
	// A report can belong to several connectors and topics. Keep each report
	// once, and only use selected source/topic associations to explain selection.
	rows, err := q.QueryContext(ctx, `SELECT source_reports.source_id,source_reports.report_id,coalesce(report_topics.topic_id,'') FROM source_reports LEFT JOIN report_topics ON report_topics.source_id=source_reports.source_id AND report_topics.report_id=source_reports.report_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	allowed := map[string]map[string]string{}
	allowedOrigins := map[string]map[string]bool{}
	associated := map[string]bool{}
	for rows.Next() {
		var sourceID, reportID, topicID string
		if err = rows.Scan(&sourceID, &reportID, &topicID); err != nil {
			return nil, err
		}
		associated[reportID] = true
		if !selectedSources[sourceID] {
			continue
		}
		name, matches := selectedTopics[topicID]
		if len(channel.TopicIDs) > 0 && !matches {
			continue
		}
		if allowed[reportID] == nil {
			allowed[reportID] = map[string]string{}
			allowedOrigins[reportID] = map[string]bool{}
		}
		allowedOrigins[reportID][sourceID] = true
		if matches {
			allowed[reportID][topicID] = name
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	for _, story := range values {
		copy := story
		copy.Sources = []domain.Article{}
		copy.TopicIDs = []string{}
		copy.Labels = []string{}
		for _, report := range story.Sources {
			if report.AcquisitionScope != story.AcquisitionScope {
				continue
			}
			matched, ok := allowed[report.ID]
			if !ok && channel.SourceIDs == nil && report.AcquisitionScope == "" && !associated[report.ID] {
				// Trusted direct imports predate connector associations. They
				// remain catalog evidence only for the implicit legacy selection.
				matched, ok = map[string]string{}, true
			}
			if !ok {
				continue
			}
			if report.FullerEvidence != nil && (!allowedOrigins[report.ID][report.FullerEvidence.SourceID] || !captureSources[report.FullerEvidence.SourceID].AcceptsFullerEvidence(*report.FullerEvidence)) {
				report.FullerEvidence = nil
			}
			copy.Sources = append(copy.Sources, report)
			for id, name := range matched {
				copy.TopicIDs = append(copy.TopicIDs, id)
				copy.Labels = append(copy.Labels, name)
			}
			if len(channel.TopicIDs) == 0 || (channel.SourceIDs == nil && !associated[report.ID]) {
				copy.Labels = append(copy.Labels, report.Labels...)
			}
		}
		if len(copy.Sources) == 0 {
			continue
		}
		if channel.SourceIDs == nil && len(copy.Sources) == len(story.Sources) {
			// Keep the legacy lead, age and topic metadata when no evidence
			// was removed. Ownership checks already ran for every report.
			story.Sources = copy.Sources
			result = append(result, story)
			continue
		}
		// A global cluster's title/summary may have come from a deselected
		// report. The scoped brief uses a supported report as its lead instead.
		lead := copy.Sources[0]
		copy.LatestPublishedAt = lead.PublishedAt
		for _, report := range copy.Sources[1:] {
			if report.PublishedAt.After(copy.LatestPublishedAt) {
				copy.LatestPublishedAt = report.PublishedAt
				lead = report
			}
		}
		if !story.LatestPublishedAt.IsZero() && story.LatestPublishedAt.Before(copy.LatestPublishedAt) {
			// A newer corroborating report cannot refresh the age of unchanged
			// coverage. Deselected developments cannot refresh it either.
			copy.LatestPublishedAt = story.LatestPublishedAt
		}
		copy.Title, copy.Summary = lead.Title, lead.Excerpt
		copy.Labels, copy.TopicIDs = domain.Unique(copy.Labels), domain.Unique(copy.TopicIDs)
		sort.Strings(copy.TopicIDs)
		sort.Strings(copy.Labels)
		result = append(result, copy)
	}
	return result, nil
}

func (s *Store) StoriesForChannel(ctx context.Context, channel domain.Channel) ([]domain.Story, error) {
	values, err := s.Stories(ctx)
	if err != nil {
		return nil, err
	}
	return s.ScopeStories(ctx, channel, values)
}

// SegmentChannel locates historical station identity without using whichever
// station happens to be selected now. Legacy standalone snapshots fall back at
// the API boundary to the original configured station.
func (s *Store) SegmentChannel(ctx context.Context, segmentID string) (string, error) {
	var channelID string
	err := s.db.QueryRowContext(ctx, `SELECT shows.channel_id FROM show_segments JOIN shows ON shows.id=show_segments.show_id WHERE show_segments.segment_id=? ORDER BY shows.created_at,shows.rowid LIMIT 1`, segmentID).Scan(&channelID)
	if err != nil {
		return "", err
	}
	return channelID, nil
}

func (s *Store) StoryCoverageForChannel(ctx context.Context, channelID string) (map[string]domain.Segment, error) {
	values, err := many[domain.Segment](ctx, s.db, `SELECT segments.data FROM segments JOIN show_segments ON segments.id=show_segments.segment_id JOIN shows ON shows.id=show_segments.show_id WHERE shows.channel_id=? ORDER BY shows.created_at,shows.rowid,show_segments.position`, channelID)
	if err != nil {
		return nil, err
	}
	result := map[string]domain.Segment{}
	for _, segment := range values {
		result[segment.StoryID] = segment
	}
	return result, nil
}
