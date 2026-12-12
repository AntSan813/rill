package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/curation"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
)

var ErrSourceLimit = errors.New("at most 10 owned sources may be enabled")

func many[T any](ctx context.Context, q querier, query string, args ...any) ([]T, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []T{}
	for rows.Next() {
		var raw []byte
		var value T
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &value); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}
func (s *Store) Sources(ctx context.Context) ([]domain.Source, error) {
	return many[domain.Source](ctx, s.db, "SELECT data FROM sources ORDER BY lower(json_extract(data,'$.name'))")
}
func (s *Store) Topics(ctx context.Context) ([]domain.Topic, error) {
	return many[domain.Topic](ctx, s.db, "SELECT data FROM topics ORDER BY lower(json_extract(data,'$.name'))")
}
func (s *Store) Connections(ctx context.Context) ([]domain.Connection, error) {
	return many[domain.Connection](ctx, s.db, "SELECT data FROM topic_sources ORDER BY topic_id,source_id")
}
func (s *Store) Source(ctx context.Context, id string) (domain.Source, error) {
	return one[domain.Source](s.db.QueryRowContext(ctx, "SELECT data FROM sources WHERE id=?", id))
}

// EnsureCatalog is a one-time migration. Existing configurations and evidence
// win on restart; old recording manifests and revision snapshots are untouched.
func (s *Store) EnsureCatalog(ctx context.Context, seed []feeds.Feed, interval int, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var exists int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM catalog_meta").Scan(&exists); err != nil {
		return err
	}
	if exists > 0 {
		return tx.Commit()
	}
	if interval < 1 {
		interval = 2
	}
	keys := map[string][]string{"AI": {"ai", "artificial intelligence", "gemini", "chatgpt", "openai", "anthropic", "claude", "notebooklm"}, "Technology": {}, "Models": {"model", "llm", "reasoning"}, "Research": {"research", "paper", "benchmark", "study"}, "Products": {"launch", "release", "introduc", "app", "feature"}, "Policy": {"regulat", "legislation", "law", "safety", "govern"}, "Business": {"funding", "acqui", "revenue", "invest", "company"}, "Infrastructure": {"chip", "gpu", "datacenter", "data center", "compute", "hardware"}}
	topicIDs := map[string]string{}
	for _, name := range domain.DefaultChannel().Labels {
		value := domain.Topic{ID: domain.Hash("topic", name), Version: 1, Name: name, Keywords: keys[name], Description: "", Enabled: true}
		raw, _ := json.Marshal(value)
		if _, err = tx.ExecContext(ctx, "INSERT INTO topics(id,version,data) VALUES(?,?,?)", value.ID, 1, raw); err != nil {
			return err
		}
		topicIDs[name] = value.ID
	}
	for _, feed := range seed {
		value := domain.Source{ID: domain.Hash("source", feed.URL), Version: 1, Name: feed.Name, Kind: "rss", URL: feed.URL, Categories: []string{"Technology"}, Access: "public", Enabled: true}
		if err = value.Validate(); err != nil {
			return err
		}
		raw, _ := json.Marshal(value)
		if _, err = tx.ExecContext(ctx, "INSERT INTO sources(id,version,data) VALUES(?,?,?)", value.ID, 1, raw); err != nil {
			return err
		}
		for _, topicID := range topicIDs {
			connection := domain.Connection{TopicID: topicID, SourceID: value.ID, Version: 1, IntervalMinutes: interval, Enabled: true}
			data, _ := json.Marshal(connection)
			if _, err = tx.ExecContext(ctx, "INSERT INTO topic_sources(topic_id,source_id,version,data) VALUES(?,?,?,?)", topicID, value.ID, 1, data); err != nil {
				return err
			}
		}
		if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO source_reports(source_id,report_id) SELECT ?,id FROM articles WHERE acquisition_scope='' AND lower(json_extract(data,'$.publisher'))=lower(?)", value.ID, value.Name); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO report_versions(report_id,version,data) SELECT id,1,data FROM articles"); err != nil {
		return err
	}
	all, err := stories(ctx, tx)
	if err != nil {
		return err
	}
	for _, story := range all {
		if story.AcquisitionScope != "" || !domain.SharedReporting(story) {
			continue
		}
		story.DevelopmentVersion = story.Development()
		story.TopicIDs = []string{}
		for _, label := range story.Labels {
			if id, ok := topicIDs[label]; ok {
				story.TopicIDs = append(story.TopicIDs, id)
				if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO story_topics(story_id,topic_id) VALUES(?,?)", story.ID, id); err != nil {
					return err
				}
			}
		}
		for _, report := range story.Sources {
			if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO story_reports(report_id,story_id) VALUES(?,?)", report.ID, story.ID); err != nil {
				return err
			}
			for _, label := range report.Labels {
				if id, ok := topicIDs[label]; ok {
					if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO report_topics(report_id,source_id,topic_id) SELECT report_id,source_id,? FROM source_reports WHERE report_id=?", id, report.ID); err != nil {
						return err
					}
				}
			}
		}
		raw, _ := json.Marshal(story)
		if _, err = tx.ExecContext(ctx, "UPDATE stories SET data=? WHERE id=?", raw, story.ID); err != nil {
			return err
		}
	}
	channels, err := many[domain.Channel](ctx, tx, "SELECT data FROM channels")
	if err != nil {
		return err
	}
	for _, channel := range channels {
		channel.TopicIDs = []string{}
		for _, label := range channel.Labels {
			if id, ok := topicIDs[label]; ok {
				channel.TopicIDs = append(channel.TopicIDs, id)
				if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO channel_topics(channel_id,topic_id) VALUES(?,?)", channel.ID, id); err != nil {
					return err
				}
			}
		}
		raw, _ := json.Marshal(channel)
		if _, err = tx.ExecContext(ctx, "UPDATE channels SET data=? WHERE id=?", raw, channel.ID); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO catalog_meta(id) VALUES(1)"); err != nil {
		return err
	}
	return tx.Commit()
}

func saveVersioned(ctx context.Context, tx *sql.Tx, table, id string, expected int, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	var result sql.Result
	if expected == 0 {
		result, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO "+table+"(id,version,data) VALUES(?,?,?)", id, 1, raw)
	} else {
		result, err = tx.ExecContext(ctx, "UPDATE "+table+" SET version=?,data=? WHERE id=? AND version=?", expected+1, raw, id, expected)
	}
	if err != nil {
		return fmt.Errorf("name already exists or configuration is invalid: %w", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return ErrConflict
	}
	return nil
}
func (s *Store) SaveSource(ctx context.Context, value domain.Source, expected int, now time.Time) (domain.Source, error) {
	value.Name = strings.TrimSpace(value.Name)
	value.Publisher = strings.TrimSpace(value.Publisher)
	value.Categories = domain.Unique(value.Categories)
	if value.FullerEvidence != nil {
		policy, err := domain.NormalizeFullerEvidencePolicy(*value.FullerEvidence)
		if err != nil {
			return value, err
		}
		value.FullerEvidence = &policy
	}
	if err := value.Validate(); err != nil {
		return value, err
	}
	value.URL, _ = domain.CanonicalURL(value.URL)
	if expected == 0 {
		value.ID = domain.Hash("source", value.URL, now.Format(time.RFC3339Nano))
		if value.OwnerID != "" {
			var nonce [12]byte
			if _, err := rand.Read(nonce[:]); err != nil {
				return value, err
			}
			value.ID = "source-" + hex.EncodeToString(nonce[:])
		}
	}
	value.Version = expected + 1
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return value, err
	}
	defer tx.Rollback()
	if expected != 0 {
		current, err := one[domain.Source](tx.QueryRowContext(ctx, "SELECT data FROM sources WHERE id=?", value.ID))
		if err != nil {
			return value, err
		}
		if current.OwnerID != value.OwnerID {
			return value, ErrConflict
		}
	}
	if value.OwnerID != "" && value.Enabled {
		var enabled int
		if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM sources WHERE id<>? AND json_extract(data,'$.owner_id')=? AND json_extract(data,'$.enabled')=1`, value.ID, value.OwnerID).Scan(&enabled); err != nil {
			return value, err
		}
		if enabled >= domain.OwnedSourceLimit {
			return value, ErrSourceLimit
		}
	}
	if err = saveVersioned(ctx, tx, "sources", value.ID, expected, value); err != nil {
		return value, err
	}
	connections, err := many[domain.Connection](ctx, tx, "SELECT data FROM topic_sources WHERE source_id=?", value.ID)
	if err != nil {
		return value, err
	}
	for _, conn := range connections {
		if value.OwnerID == "" {
			conn.NextDue = time.Time{}
		} else {
			conn.NextDue = ownedConnectionDue(conn)
		}
		conn.Version++
		raw, _ := json.Marshal(conn)
		if _, err = tx.ExecContext(ctx, "UPDATE topic_sources SET version=?,data=? WHERE topic_id=? AND source_id=?", conn.Version, raw, conn.TopicID, conn.SourceID); err != nil {
			return value, err
		}
	}
	for _, conn := range connections {
		topic, err := one[domain.Topic](tx.QueryRowContext(ctx, "SELECT data FROM topics WHERE id=?", conn.TopicID))
		if err != nil {
			return value, err
		}
		if err = reclassifySourceTopic(ctx, tx, topic, value.ID, now); err != nil {
			return value, err
		}
	}
	err = recordEvent(ctx, tx, domain.PipelineEvent{At: now, Kind: "source_saved", SourceID: value.ID, Message: value.Name + " source configuration saved"})
	if err != nil {
		return value, err
	}
	return value, tx.Commit()
}
func (s *Store) SaveTopic(ctx context.Context, value domain.Topic, expected int, now time.Time) (domain.Topic, error) {
	value.Name = strings.TrimSpace(value.Name)
	value.Keywords = domain.Unique(value.Keywords)
	if err := value.Validate(); err != nil {
		return value, err
	}
	if expected == 0 {
		value.ID = domain.Hash("topic", value.Name, now.Format(time.RFC3339Nano))
	}
	value.Version = expected + 1
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return value, err
	}
	defer tx.Rollback()
	if err = saveVersioned(ctx, tx, "topics", value.ID, expected, value); err != nil {
		return value, err
	}
	if err = reclassifyTopic(ctx, tx, value, now); err != nil {
		return value, err
	}
	if err = recordEvent(ctx, tx, domain.PipelineEvent{At: now, Kind: "topic_saved", TopicID: value.ID, Message: value.Name + " topic rules saved and cached reports reclassified"}); err != nil {
		return value, err
	}
	return value, tx.Commit()
}
func (s *Store) SaveConnection(ctx context.Context, value domain.Connection, expected int, now time.Time) (domain.Connection, error) {
	if value.IntervalMinutes < 1 || value.IntervalMinutes > 10080 {
		return value, fmt.Errorf("fetch interval must be 1–10080 minutes")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return value, err
	}
	defer tx.Rollback()
	topic, err := one[domain.Topic](tx.QueryRowContext(ctx, "SELECT data FROM topics WHERE id=?", value.TopicID))
	if err != nil {
		return value, err
	}
	source, err := one[domain.Source](tx.QueryRowContext(ctx, "SELECT data FROM sources WHERE id=?", value.SourceID))
	if err != nil {
		return value, err
	}
	if source.Kind == "website" && value.IntervalMinutes < domain.WebsiteMinIntervalMinutes {
		return value, fmt.Errorf("website sources require a fetch interval of at least %d minutes", domain.WebsiteMinIntervalMinutes)
	}
	if source.OwnerID != "" && value.IntervalMinutes < domain.OwnedSourceMinIntervalMinutes {
		return value, fmt.Errorf("owned sources require a fetch interval of at least %d minutes", domain.OwnedSourceMinIntervalMinutes)
	}
	old, err := one[domain.Connection](tx.QueryRowContext(ctx, "SELECT data FROM topic_sources WHERE topic_id=? AND source_id=?", value.TopicID, value.SourceID))
	if err != nil && !errors.Is(err, ErrNotFound) {
		return value, err
	}
	if (err == nil && old.Version != expected) || (errors.Is(err, ErrNotFound) && expected != 0) {
		return value, ErrConflict
	}
	value.Version = expected + 1
	value.LastAttempt = old.LastAttempt
	value.LastSuccess = old.LastSuccess
	value.NextDue = time.Time{}
	if source.OwnerID != "" {
		value.NextDue = old.NextDue
		value.NextDue = ownedConnectionDue(value)
	}
	value.Error = ""
	raw, _ := json.Marshal(value)
	if _, err = tx.ExecContext(ctx, "INSERT INTO topic_sources(topic_id,source_id,version,data) VALUES(?,?,?,?) ON CONFLICT(topic_id,source_id) DO UPDATE SET version=excluded.version,data=excluded.data", value.TopicID, value.SourceID, value.Version, raw); err != nil {
		return value, err
	}
	if err = reclassifySourceTopic(ctx, tx, topic, value.SourceID, now); err != nil {
		return value, err
	}
	if err = recordEvent(ctx, tx, domain.PipelineEvent{At: now, Kind: "connection_saved", TopicID: value.TopicID, SourceID: value.SourceID, Message: fmt.Sprintf("Connection saved: every %d minutes; enabled=%t", value.IntervalMinutes, value.Enabled)}); err != nil {
		return value, err
	}
	return value, tx.Commit()
}

func ownedConnectionDue(value domain.Connection) time.Time {
	due := value.NextDue
	if !value.LastAttempt.IsZero() {
		floor := value.LastAttempt.Add(time.Duration(value.IntervalMinutes) * time.Minute)
		if due.Before(floor) {
			due = floor
		}
	}
	return due
}

func reclassifyTopic(ctx context.Context, tx *sql.Tx, topic domain.Topic, now time.Time) error {
	return reclassifySourceTopic(ctx, tx, topic, "", now)
}

func reclassifySourceTopic(ctx context.Context, tx *sql.Tx, topic domain.Topic, sourceID string, now time.Time) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM report_topics WHERE topic_id=? AND (?='' OR source_id=?)", topic.ID, sourceID, sourceID); err != nil {
		return err
	}
	reports, err := many[domain.Article](ctx, tx, `SELECT articles.data FROM articles WHERE id IN (SELECT source_reports.report_id FROM source_reports JOIN topic_sources ON source_reports.source_id=topic_sources.source_id JOIN sources ON sources.id=source_reports.source_id WHERE topic_sources.topic_id=? AND (?='' OR source_reports.source_id=?) AND json_extract(topic_sources.data,'$.enabled')=1 AND json_extract(sources.data,'$.enabled')=1)`, topic.ID, sourceID, sourceID)
	if err != nil {
		return err
	}
	for _, report := range reports {
		if !curation.MatchesTopic(report, topic) {
			continue
		}
		evidenceOrigin := ""
		if report.FullerEvidence != nil && report.FullerEvidence.Status == "in_feed" {
			plain := report
			plain.FullerEvidence = nil
			if !curation.MatchesTopic(plain, topic) {
				origin, err := one[domain.Source](tx.QueryRowContext(ctx, "SELECT data FROM sources WHERE id=?", report.FullerEvidence.SourceID))
				if errors.Is(err, ErrNotFound) {
					continue
				}
				if err != nil {
					return err
				}
				if !origin.AcceptsFullerEvidence(*report.FullerEvidence) {
					continue
				}
				evidenceOrigin = origin.ID
			}
		}
		if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO report_topics(report_id,source_id,topic_id) SELECT report_id,source_id,? FROM source_reports WHERE report_id=? AND (?='' OR source_id=?) AND (?='' OR source_id=?) AND source_id IN (SELECT topic_sources.source_id FROM topic_sources JOIN sources ON sources.id=topic_sources.source_id WHERE topic_id=? AND json_extract(topic_sources.data,'$.enabled')=1 AND json_extract(sources.data,'$.enabled')=1)`, topic.ID, report.ID, sourceID, sourceID, evidenceOrigin, evidenceOrigin, topic.ID); err != nil {
			return err
		}
		var storyID string
		err = tx.QueryRowContext(ctx, "SELECT story_id FROM story_reports WHERE report_id=?", report.ID).Scan(&storyID)
		if errors.Is(err, sql.ErrNoRows) {
			if _, err = importArticles(ctx, tx, []domain.Article{report}, now, true, 0, nil); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
	}
	all, err := many[domain.Story](ctx, tx, `SELECT data FROM stories WHERE ?='' OR id IN (SELECT story_reports.story_id FROM story_reports JOIN source_reports ON source_reports.report_id=story_reports.report_id WHERE source_reports.source_id=?)`, sourceID, sourceID)
	if err != nil {
		return err
	}
	for _, story := range all {
		if _, err = syncStoryTopics(ctx, tx, &story, now, true); err != nil {
			return err
		}
	}
	return nil
}

// Topic membership is derived from report classifications, never from feed categories.
func syncStoryTopics(ctx context.Context, tx *sql.Tx, story *domain.Story, now time.Time, snapshot bool) (bool, error) {
	if !domain.SharedReporting(*story) {
		return false, nil
	}
	topics, err := many[domain.Topic](ctx, tx, `SELECT data FROM topics WHERE id IN (SELECT report_topics.topic_id FROM report_topics JOIN story_reports ON report_topics.report_id=story_reports.report_id WHERE story_reports.story_id=?) AND json_extract(data,'$.enabled')=1 ORDER BY id`, story.ID)
	if err != nil {
		return false, err
	}
	ids, names := []string{}, []string{}
	for _, topic := range topics {
		ids = append(ids, topic.ID)
		names = append(names, topic.Name)
	}
	changed := !sameTerms(ids, story.TopicIDs) || !sameTerms(names, story.Labels)
	if _, err = tx.ExecContext(ctx, "DELETE FROM story_topics WHERE story_id=?", story.ID); err != nil {
		return false, err
	}
	for _, id := range ids {
		if _, err = tx.ExecContext(ctx, "INSERT INTO story_topics(story_id,topic_id) VALUES(?,?)", story.ID, id); err != nil {
			return false, err
		}
	}
	if !changed {
		return false, nil
	}
	story.DevelopmentVersion = story.Development()
	story.TopicIDs = ids
	story.Labels = names
	if snapshot {
		story.Version++
		story.UpdatedAt = now
		story.ChangeKind = "classification"
		story.ChangeReason = "Topic rules or source connections changed"
		if err = saveStory(ctx, tx, *story); err != nil {
			return false, err
		}
		err = recordEvent(ctx, tx, domain.PipelineEvent{At: now, Kind: "story_classified", StoryID: story.ID, Message: story.ChangeReason})
	}
	return true, err
}

func sameTerms(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	seen := map[string]bool{}
	for _, v := range a {
		seen[v] = true
	}
	for _, v := range b {
		if !seen[v] {
			return false
		}
	}
	return true
}

func (s *Store) ChannelTopicIDs(ctx context.Context, labels []string) ([]string, error) {
	topics, err := s.Topics(ctx)
	if err != nil {
		return nil, err
	}
	ids := []string{}
	for _, label := range labels {
		found := false
		for _, topic := range topics {
			if topic.Enabled && topic.Name == label {
				ids = append(ids, topic.ID)
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("choose an enabled topic")
		}
	}
	return ids, nil
}
