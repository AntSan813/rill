package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial/limits"
	"github.com/AntSan813/rill/internal/plans"
)

var (
	ErrDraftChanged            = errors.New("creator draft changed")
	ErrPublishOperationChanged = errors.New("publication request id reused with different payload")
	ErrPublicationChanged      = errors.New("current publication changed")
	ErrNewerDevelopment        = errors.New("the reported draft pins an older development")
	ErrCreatorInvalid          = errors.New("invalid creator content")
)

// ensureCreatorSchema adds private drafts and immutable publication mappings.
// It neither rewrites legacy publications/completions nor claims their scope.
func (s *Store) ensureCreatorSchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS creator_drafts(
id TEXT PRIMARY KEY, station_id TEXT NOT NULL REFERENCES channels(id), owner_id TEXT NOT NULL,
revision INTEGER NOT NULL CHECK(revision>=1), data TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS creator_draft_owner ON creator_drafts(station_id,owner_id);
CREATE TABLE IF NOT EXISTS station_publications(
id TEXT PRIMARY KEY, station_id TEXT NOT NULL REFERENCES channels(id),
segment_id TEXT NOT NULL UNIQUE REFERENCES segments(id), story_id TEXT NOT NULL REFERENCES stories(id),
data TEXT NOT NULL, superseded_at TEXT, withdrawn_at TEXT);
CREATE UNIQUE INDEX IF NOT EXISTS station_publication_current
ON station_publications(station_id,story_id) WHERE superseded_at IS NULL;
CREATE TABLE IF NOT EXISTS creator_publish_operations(
station_id TEXT NOT NULL REFERENCES channels(id), request_id TEXT NOT NULL,
payload_hash TEXT NOT NULL, publication_id TEXT NOT NULL REFERENCES station_publications(id),
PRIMARY KEY(station_id,request_id));`)
	return err
}

func creatorStation(ctx context.Context, q querier, id, actor string, admin, edit bool) (domain.Channel, error) {
	if auth.IsOperator(ctx) {
		// The synthetic audit identity grants no legacy listener ownership.
		actor = ""
	}
	value, err := channelWithBrief(ctx, q, id)
	if err != nil {
		return value, err
	}
	value = stationDefaults(value)
	owner := actor != "" && actor == value.OwnerID && value.OwnerID != "system"
	if value.HiddenFrom(actor) || !admin && (edit && !owner || !edit && !owner && value.OwnerID != "system" && value.Visibility != "public" && value.Visibility != "community") {
		return value, ErrNotFound
	}
	return value, nil
}

func creatorDraft(ctx context.Context, q querier, stationID, id string) (domain.CreatorDraft, error) {
	var value domain.CreatorDraft
	var raw []byte
	err := q.QueryRowContext(ctx, "SELECT owner_id,data FROM creator_drafts WHERE station_id=? AND id=?", stationID, id).Scan(&value.OwnerID, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return value, ErrNotFound
	}
	if err != nil {
		return value, err
	}
	err = json.Unmarshal(raw, &value)
	return value, err
}

func (s *Store) CreatorDraft(ctx context.Context, stationID, id, actor string, admin bool) (domain.CreatorDraft, error) {
	if _, err := creatorStation(ctx, s.db, stationID, actor, admin, true); err != nil {
		return domain.CreatorDraft{}, err
	}
	return creatorDraft(ctx, s.db, stationID, id)
}

func (s *Store) CreatorDrafts(ctx context.Context, stationID, actor string, admin bool) ([]domain.CreatorDraft, error) {
	if _, err := creatorStation(ctx, s.db, stationID, actor, admin, true); err != nil {
		return nil, err
	}
	return many[domain.CreatorDraft](ctx, s.db, "SELECT data FROM creator_drafts WHERE station_id=? ORDER BY rowid DESC", stationID)
}

type publicationScanner interface{ Scan(...any) error }

func scanPublication(row publicationScanner) (domain.Publication, error) {
	var value domain.Publication
	var raw []byte
	var superseded, withdrawn sql.NullString
	err := row.Scan(&raw, &superseded, &withdrawn)
	if errors.Is(err, sql.ErrNoRows) {
		return value, ErrNotFound
	}
	if err != nil {
		return value, err
	}
	if err = json.Unmarshal(raw, &value); err != nil {
		return value, err
	}
	if superseded.Valid {
		value.SupersededAt, err = time.Parse(sqlTimeLayout, superseded.String)
	}
	if err == nil && withdrawn.Valid {
		value.WithdrawnAt, err = time.Parse(sqlTimeLayout, withdrawn.String)
	}
	return value, err
}

func publication(ctx context.Context, q querier, stationID, id string) (domain.Publication, error) {
	return scanPublication(q.QueryRowContext(ctx, "SELECT data,superseded_at,withdrawn_at FROM station_publications WHERE station_id=? AND id=?", stationID, id))
}

func publicationForSegment(ctx context.Context, q querier, stationID, segmentID string) (domain.Publication, error) {
	return scanPublication(q.QueryRowContext(ctx, "SELECT data,superseded_at,withdrawn_at FROM station_publications WHERE station_id=? AND segment_id=?", stationID, segmentID))
}

func (s *Store) Publication(ctx context.Context, stationID, id string) (domain.Publication, error) {
	return publication(ctx, s.db, stationID, id)
}

func (s *Store) PublicationForSegment(ctx context.Context, stationID, segmentID string) (domain.Publication, error) {
	return publicationForSegment(ctx, s.db, stationID, segmentID)
}

func (s *Store) StationPublications(ctx context.Context, stationID string) ([]domain.Publication, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT data,superseded_at,withdrawn_at FROM station_publications WHERE station_id=? ORDER BY rowid DESC", stationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []domain.Publication{}
	for rows.Next() {
		value, err := scanPublication(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, value)
	}
	return result, rows.Err()
}

func sourceSegmentAccess(ctx context.Context, q querier, segmentID, preferredStation, actor string, admin bool) (domain.Channel, *domain.Publication, error) {
	rows, err := q.QueryContext(ctx, `SELECT DISTINCT shows.channel_id FROM show_segments JOIN shows ON shows.id=show_segments.show_id WHERE show_segments.segment_id=? ORDER BY CASE WHEN shows.channel_id=? THEN 0 ELSE 1 END,shows.channel_id`, segmentID, preferredStation)
	if err != nil {
		return domain.Channel{}, nil, err
	}
	stationIDs := []string{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return domain.Channel{}, nil, err
		}
		stationIDs = append(stationIDs, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return domain.Channel{}, nil, err
	}
	for _, id := range stationIDs {
		channel, err := creatorStation(ctx, q, id, actor, admin, false)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return channel, nil, err
		}
		if allowed, err := frameSegmentPrerequisite(ctx, q, id, segmentID, actor); err != nil {
			return channel, nil, err
		} else if !allowed {
			continue
		}
		pub, err := publicationForSegment(ctx, q, id, segmentID)
		if errors.Is(err, ErrNotFound) {
			return channel, nil, nil
		}
		if err != nil {
			return channel, nil, err
		}
		if domain.CanReadPublication(channel, pub, actor, admin) {
			return channel, &pub, nil
		}
	}
	return domain.Channel{}, nil, ErrNotFound
}

// SegmentStorySnapshot projects only the immutable published story evidence.
// It never reads mutable shared report/story bodies. Related memories are not
// used as the report-age anchor of the story being edited.
func SegmentStorySnapshot(segment domain.Segment) domain.Story {
	story := domain.Story{ID: segment.StoryID, Origin: segment.Origin, Title: segment.Title, Summary: segment.Context, References: segment.References, Version: segment.StoryVersion, DevelopmentVersion: segment.Development(), FirstSeen: segment.CreatedAt, UpdatedAt: segment.CreatedAt, Sources: []domain.Article{}, Labels: []string{}, TopicIDs: []string{}}
	if story.Origin == "" {
		story.Origin = domain.OriginReported
	}
	if story.Origin == domain.OriginCreator {
		story.ChannelID = segment.ChannelID
	}
	for _, source := range segment.ReportSources() {
		story.Sources = append(story.Sources, source)
		story.Labels = append(story.Labels, source.Labels...)
		if source.PublishedAt.After(story.LatestPublishedAt) {
			story.LatestPublishedAt = source.PublishedAt
		}
	}
	if story.Summary == "" && len(story.Sources) > 0 {
		story.Summary = story.Sources[0].Excerpt
	}
	story.Labels = domain.Unique(story.Labels)
	return story
}

func creatorValidation(err error) error { return fmt.Errorf("%w: %v", ErrCreatorInvalid, err) }

// CreateCreatorDraft copies only a proven authorized publication. A blank
// original has no fabricated report/source rows or invented citation URL.
func (s *Store) CreateCreatorDraft(ctx context.Context, value domain.CreatorDraft, actor string, admin bool, now time.Time) (domain.CreatorDraft, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return value, err
	}
	defer tx.Rollback()
	channel, err := creatorStation(ctx, tx, value.StationID, actor, admin, true)
	if err != nil {
		return value, err
	}
	if err := checkCreatorCredential(ctx, tx, channel.ID, plans.WriteScripts, now); err != nil {
		return value, err
	}
	value, err = createCreatorDraft(ctx, tx, value, channel, actor, admin, now)
	if err != nil {
		return value, err
	}
	return value, tx.Commit()
}

func createCreatorDraft(ctx context.Context, tx *sql.Tx, value domain.CreatorDraft, channel domain.Channel, actor string, admin bool, now time.Time) (domain.CreatorDraft, error) {
	var err error
	if !channel.ManualPublication() || channel.OwnerID == "system" {
		return value, creatorValidation(fmt.Errorf("creator drafts require a manual creator station"))
	}
	if err := validateCreatorClientKey(value.ID, "a draft id"); err != nil {
		return value, err
	}
	if value.ExternalID != "" {
		if err := validateCreatorClientKey(value.ExternalID, "an external draft id"); err != nil {
			return value, err
		}
	}
	value.OwnerID, value.Revision = channel.OwnerID, 1
	value.Origin, value.StoryID = domain.OriginCreator, domain.Hash("creator-story-v1", channel.ID, value.ID)
	value.CreatedAt, value.UpdatedAt = now.UTC(), now.UTC()
	value.Evidence = []domain.Article{}
	value.SourceCoverage = nil
	value.CopiedStoryReferences, value.CopiedReferenceAudience = []domain.StoryDocumentSnapshot{}, ""
	value.Review = "creator-authored-unreviewed"
	if value.FromSegmentID != "" {
		sourceStation, sourcePublication, err := sourceSegmentAccess(ctx, tx, value.FromSegmentID, channel.ID, actor, admin)
		if err != nil {
			return value, err
		}
		if err := checkCreatorCredential(ctx, tx, sourceStation.ID, plans.ReadStories, now); err != nil {
			return value, err
		}
		segment, err := one[domain.Segment](tx.QueryRowContext(ctx, "SELECT data FROM segments WHERE id=?", value.FromSegmentID))
		if err != nil {
			return value, err
		}
		sourceCoverage, err := stationCoverage(ctx, tx, sourceStation.ID, value.FromSegmentID)
		if err != nil {
			return value, err
		}
		value.SourceCoverage = &sourceCoverage
		for _, source := range segment.Sources {
			if _, err := domain.PublicReferenceURL(source.URL); err != nil {
				return value, creatorValidation(err)
			}
		}
		value.StorySnapshot = SegmentStorySnapshot(segment)
		if sourcePublication != nil {
			value.StorySnapshot = sourcePublication.StorySnapshot
		}
		value.Origin = value.StorySnapshot.Origin
		if value.Origin == domain.OriginFrame {
			value.Origin = domain.OriginCreator
			value.StorySnapshot.Origin = domain.OriginCreator
		}
		if domain.SharedReporting(value.StorySnapshot) || sourceStation.ID == channel.ID {
			value.StoryID = segment.StoryID
		}
		value.Content = domain.CreatorContent{Title: segment.Title, Context: value.StorySnapshot.Summary, References: segment.References, Turns: segment.Turns}
		value.CopiedStoryReferences = append([]domain.StoryDocumentSnapshot{}, segment.StoryReferences...)
		if len(value.CopiedStoryReferences) > 0 {
			value.CopiedReferenceAudience = "private"
			if sourcePublication != nil && (sourcePublication.Audience == "community" || sourcePublication.Audience == "public") {
				value.CopiedReferenceAudience = "community"
			}
		}
		value.Evidence, value.SourceReview = segment.Sources, segment.Review
		if segment.Origin == domain.OriginFrame {
			// Preserve distinct frozen revisions even when current and historical
			// evidence share a report ID. Citations still use the existing IDs.
			value.Evidence = append([]domain.Article{}, segment.Sources...)
			seen := map[string]bool{}
			for _, report := range value.Evidence {
				seen[domain.JSONHash(report)] = true
			}
			for _, memory := range segment.Memories {
				for _, report := range memory.Sources {
					key := domain.JSONHash(report)
					if !seen[key] {
						value.Evidence = append(value.Evidence, report)
						seen[key] = true
					}
				}
			}
		}
		if segment.SourceReview != "" {
			value.SourceReview = segment.SourceReview
		} else if sourcePublication != nil && sourcePublication.SourceReview != "" {
			value.SourceReview = sourcePublication.SourceReview
		}
		value.Review = "creator-edited-unreviewed"
	}
	value.Content, err = domain.NormalizeCreatorContent(value.Content)
	if err != nil {
		return value, creatorValidation(err)
	}
	if _, err := creatorStoryDocuments(ctx, tx, channel, value.Content.StoryReferences); err != nil {
		return value, err
	}
	if err := validateCreatorDraftStoryReferences(ctx, tx, channel, value); err != nil {
		return value, err
	}
	value.StorySnapshot.ID, value.StorySnapshot.Origin = value.StoryID, value.Origin
	if value.Origin == domain.OriginCreator {
		value.StorySnapshot.ChannelID = channel.ID
		value.StorySnapshot.Sources = []domain.Article{}
		value.StorySnapshot.DevelopmentVersion = 1
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return value, err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO creator_drafts(id,station_id,owner_id,revision,data) VALUES(?,?,?,?,?)", value.ID, channel.ID, channel.OwnerID, value.Revision, raw)
	if err != nil {
		return value, err
	}
	return value, nil
}

func (s *Store) SaveCreatorDraft(ctx context.Context, stationID, id, actor string, admin bool, expected int, content domain.CreatorContent, now time.Time) (domain.CreatorDraft, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.CreatorDraft{}, err
	}
	defer tx.Rollback()
	channel, err := creatorStation(ctx, tx, stationID, actor, admin, true)
	if err != nil {
		return domain.CreatorDraft{}, err
	}
	if err := checkCreatorCredential(ctx, tx, stationID, plans.WriteScripts, now); err != nil {
		return domain.CreatorDraft{}, err
	}
	value, err := saveCreatorDraft(ctx, tx, channel, id, expected, content, now)
	if err != nil {
		return value, err
	}
	return value, tx.Commit()
}

func saveCreatorDraft(ctx context.Context, tx *sql.Tx, channel domain.Channel, id string, expected int, content domain.CreatorContent, now time.Time) (domain.CreatorDraft, error) {
	stationID := channel.ID
	value, err := creatorDraft(ctx, tx, stationID, id)
	if err != nil {
		return value, err
	}
	if expected < 1 || value.Revision != expected {
		return value, ErrDraftChanged
	}
	content, err = domain.NormalizeCreatorContent(content)
	if err != nil {
		return value, creatorValidation(err)
	}
	if _, err := creatorStoryDocuments(ctx, tx, channel, value.Content.StoryReferences); err != nil {
		return value, err
	}
	if _, err := creatorStoryDocuments(ctx, tx, channel, content.StoryReferences); err != nil {
		return value, err
	}
	value.Content, value.Revision, value.UpdatedAt = content, expected+1, now.UTC()
	if err := validateCreatorDraftStoryReferences(ctx, tx, channel, value); err != nil {
		return value, err
	}
	value.Review = "creator-authored-unreviewed"
	if value.Generation != nil {
		// A saved edit no longer has the writer's original length decision.
		value.Generation.Length = nil
	}
	if value.FromSegmentID != "" {
		value.Review = "creator-edited-unreviewed"
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return value, err
	}
	result, err := tx.ExecContext(ctx, "UPDATE creator_drafts SET revision=?,data=? WHERE station_id=? AND id=? AND revision=?", value.Revision, raw, stationID, id, expected)
	if err != nil {
		return value, err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return value, err
	}
	if changed != 1 {
		return value, ErrDraftChanged
	}
	return value, nil
}

type CreatorPublishRequest struct {
	Revision        int    `json:"revision"`
	SettingsVersion int    `json:"settings_version"`
	RequestID       string `json:"request_id"`
	ChangeKind      string `json:"change_kind"`
	Audience        string `json:"audience,omitempty"`
}

type CreatorPublishResult struct {
	Publication domain.Publication `json:"publication"`
	Segment     domain.Segment     `json:"segment"`
}

func creatorPublishable(draft domain.CreatorDraft, channel domain.Channel) error {
	if draft.Content.Title == "" || len(draft.Content.Turns) < 2 || len(draft.Content.Turns) > limits.MaxGeneratedScriptTurns {
		return fmt.Errorf("give the segment a title and 2–%d speaker turns", limits.MaxGeneratedScriptTurns)
	}
	hosts, citations := map[string]bool{}, map[string]bool{}
	for _, host := range channel.Hosts {
		hosts[host.ID] = true
	}
	if len(hosts) < 2 {
		return fmt.Errorf("configure at least two hosts")
	}
	for _, source := range draft.Evidence {
		citations[source.ID] = true
	}
	for _, reference := range draft.Content.References {
		citations[reference.ID] = true
	}
	for _, reference := range draft.Content.StoryReferences {
		citations[reference.DocumentID] = true
	}
	for _, reference := range draft.CopiedStoryReferences {
		citations[reference.ID] = true
	}
	words := 0
	for _, turn := range draft.Content.Turns {
		if !hosts[turn.HostID] || strings.TrimSpace(turn.Text) == "" || turn.Kind != "fact" && turn.Kind != "question" && turn.Kind != "commentary" {
			return fmt.Errorf("use nonempty turns with a configured host and fact, question or commentary kind")
		}
		for _, id := range turn.SourceIDs {
			if !citations[id] {
				return fmt.Errorf("a turn cites a reference outside this draft's evidence")
			}
		}
		words += len(strings.Fields(turn.Text))
	}
	if words > limits.ScriptWordCeiling {
		return fmt.Errorf("the script exceeds the single-recording word ceiling")
	}
	return nil
}

func (s *Store) PublishCreatorDraft(ctx context.Context, stationID, draftID, actor, handle string, admin bool, request CreatorPublishRequest, now time.Time) (CreatorPublishResult, error) {
	var result CreatorPublishResult
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	channel, err := creatorStation(ctx, tx, stationID, actor, admin, true)
	if err != nil {
		return result, err
	}
	if err := checkCreatorCredential(ctx, tx, stationID, plans.PublishScripts, now); err != nil {
		return result, err
	}
	payloadHash := domain.JSONHash(struct {
		DraftID string
		Request CreatorPublishRequest
	}{draftID, request})
	var priorHash, priorID string
	err = tx.QueryRowContext(ctx, "SELECT payload_hash,publication_id FROM creator_publish_operations WHERE station_id=? AND request_id=?", stationID, request.RequestID).Scan(&priorHash, &priorID)
	if err == nil {
		if priorHash != payloadHash {
			return result, ErrPublishOperationChanged
		}
		result.Publication, err = publication(ctx, tx, stationID, priorID)
		if err == nil {
			result.Segment, err = one[domain.Segment](tx.QueryRowContext(ctx, "SELECT data FROM segments WHERE id=?", result.Publication.SegmentID))
		}
		if err == nil {
			references := []domain.StoryDocumentReference{}
			for _, reference := range result.Publication.StoryReferences {
				references = append(references, domain.StoryDocumentReference{DocumentID: reference.ID, Revision: reference.Revision})
			}
			err = checkCreatorDocumentScope(ctx, tx, stationID, references)
		}
		return result, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return result, err
	}
	if request.RequestID == "" || len(request.RequestID) > 128 {
		return result, creatorValidation(fmt.Errorf("provide a publication request id within 128 characters"))
	}
	if !channel.ManualPublication() {
		return result, creatorValidation(fmt.Errorf("creator publication requires a manual station"))
	}
	if channel.SettingsVersion != request.SettingsVersion {
		return result, ErrConflict
	}
	draft, err := creatorDraft(ctx, tx, stationID, draftID)
	if err != nil {
		return result, err
	}
	if draft.Revision != request.Revision || request.Revision < 1 {
		return result, ErrDraftChanged
	}
	if channel.SourceMode == domain.SourcesOriginalOnly && draft.Origin != domain.OriginCreator {
		return result, creatorValidation(fmt.Errorf("original-only stations publish original authored stories"))
	}
	if err := creatorPublishable(draft, channel); err != nil {
		return result, creatorValidation(err)
	}
	audience := request.Audience
	if audience == "" {
		audience = channel.Visibility
	}
	if audience != "private" && audience != "community" {
		return result, creatorValidation(fmt.Errorf("choose private or community publication audience"))
	}
	storyReferences, err := creatorStoryDocumentSnapshots(ctx, tx, channel, draft, audience)
	if err != nil {
		return result, err
	}
	story := draft.StorySnapshot
	story.Title, story.Summary, story.References = draft.Content.Title, draft.Content.Context, draft.Content.References
	freshAt := story.LatestPublishedAt
	if draft.Origin == domain.OriginCreator {
		previous, readErr := one[domain.Story](tx.QueryRowContext(ctx, "SELECT data FROM stories WHERE id=?", draft.StoryID))
		if readErr != nil && !errors.Is(readErr, ErrNotFound) {
			return result, readErr
		}
		if readErr == nil && (previous.Origin != domain.OriginCreator || previous.ChannelID != stationID) {
			return result, ErrNotFound
		}
		story.ID, story.Origin, story.ChannelID, story.Version, story.DevelopmentVersion = draft.StoryID, domain.OriginCreator, stationID, previous.Version+1, 1
		story.Sources, story.Labels, story.TopicIDs = []domain.Article{}, []string{}, []string{}
		if draft.Group != nil {
			story.Sources = append([]domain.Article{}, draft.Evidence...)
			story.AcquisitionScope = draft.Group.AcquisitionScope
		}
		story.FirstSeen, story.UpdatedAt, story.LatestPublishedAt = previous.FirstSeen, now.UTC(), now.UTC()
		if story.FirstSeen.IsZero() {
			story.FirstSeen = now.UTC()
		}
		story.Breaking = false
		freshAt = now.UTC()
	} else {
		latest, err := one[domain.Story](tx.QueryRowContext(ctx, "SELECT data FROM stories WHERE id=?", draft.StoryID))
		if err != nil {
			return result, err
		}
		if !domain.SharedReporting(latest) {
			return result, ErrNotFound
		}
		if latest.Development() != story.Development() {
			return result, ErrNewerDevelopment
		}
	}
	current, err := scanPublication(tx.QueryRowContext(ctx, "SELECT data,superseded_at,withdrawn_at FROM station_publications WHERE station_id=? AND story_id=? AND superseded_at IS NULL", stationID, draft.StoryID))
	var predecessor *domain.Publication
	if err == nil {
		predecessor = &current
	} else if !errors.Is(err, ErrNotFound) {
		return result, err
	}
	pubID := domain.Hash("creator-publication-v1", stationID, draftID, fmt.Sprint(draft.Revision))
	segmentID := domain.Hash("creator-segment-v1", pubID)
	pub := domain.Publication{Group: draft.Group, ID: pubID, SegmentID: segmentID, StationID: stationID, StoryID: story.ID, DraftID: draftID, ScriptRevision: draft.Revision, SettingsVersion: channel.SettingsVersion, Origin: draft.Origin, AuthorKind: "creator", AuthorHandle: handle, Audience: audience, Review: draft.Review, SourceReview: draft.SourceReview, Development: story.Development(), FirstEligibleAt: freshAt, StorySnapshot: story, Hosts: channel.Hosts}
	pub.StoryReferences = storyReferences
	lineage := predecessor
	if source := draft.SourceCoverage; source != nil && source.StationID == stationID && source.Coverage.StationID == stationID && source.Coverage.StoryID == story.ID && source.Coverage.Valid() {
		if predecessor == nil {
			// Bridge only the exact authorized same-station association. The
			// global factual development stays on the story/segment snapshot.
			pub.CoverageDevelopment = source.Coverage.Development
			lineage = &domain.Publication{ID: source.PublicationID, StationID: stationID, StoryID: story.ID, Development: story.Development(), CoverageDevelopment: source.Coverage.Development, TreatmentEpoch: source.Coverage.TreatmentEpoch, CorrectionEpoch: source.Coverage.CorrectionEpoch, FirstEligibleAt: source.FirstEligibleAt}
		} else if predecessor.CoverageDevelopment > 0 && source.Provenance != domain.CoverageLegacy {
			if source.Coverage.Development < predecessor.Coverage().Development {
				return result, ErrNewerDevelopment
			}
			pub.CoverageDevelopment = source.Coverage.Development
		}
	}
	pub, err = domain.PlanCreatorPublication(lineage, pub, request.ChangeKind, now)
	if err != nil {
		return result, creatorValidation(err)
	}
	// Two different operations cannot republish one immutable draft revision.
	var exists int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM station_publications WHERE id=?", pub.ID).Scan(&exists); err != nil {
		return result, err
	}
	if exists != 0 {
		return result, ErrPublicationChanged
	}
	if draft.Origin == domain.OriginCreator {
		story.LatestPublishedAt = pub.FirstEligibleAt
		pub.StorySnapshot = story
		if err = saveStory(ctx, tx, story); err != nil {
			return result, err
		}
	}
	words := 0
	for _, turn := range draft.Content.Turns {
		words += len(strings.Fields(turn.Text))
	}
	segment := domain.Segment{ID: segmentID, PublicationID: pub.ID, ChannelID: stationID, CacheKey: domain.Hash("creator-script-v1", pub.ID), Origin: draft.Origin, Context: draft.Content.Context, References: draft.Content.References, AuthorKind: pub.AuthorKind, AuthorHandle: handle, ScriptRevision: draft.Revision, Hosts: channel.Hosts, StoryID: story.ID, StoryVersion: story.Version, DevelopmentVersion: story.Development(), Title: draft.Content.Title, Mode: "authored", Turns: draft.Content.Turns, Sources: draft.Evidence, Memories: []domain.Memory{}, CreatedAt: now.UTC(), EstimatedSeconds: (words*2 + 4) / 5, Writer: "creator", Review: draft.Review, SourceReview: draft.SourceReview}
	if draft.Generation != nil && draft.Review == "model-reviewed" {
		segment.Writer = draft.Generation.Writer.Name
		segment.Length = draft.Generation.Length
	}
	segment.StoryReferences = storyReferences
	for _, source := range story.Sources {
		segment.ReportIDs = append(segment.ReportIDs, source.ID)
	}
	raw, err := json.Marshal(segment)
	if err != nil {
		return result, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO segments(id,story_id,story_version,cache_key,data) VALUES(?,?,?,?,?)", segment.ID, story.ID, story.Version, segment.CacheKey, raw); err != nil {
		return result, err
	}
	// Immediate UNIQUE constraints require superseding the predecessor first.
	if predecessor != nil {
		changed, err := tx.ExecContext(ctx, "UPDATE station_publications SET superseded_at=? WHERE id=? AND superseded_at IS NULL", now.UTC().Format(sqlTimeLayout), predecessor.ID)
		if err != nil {
			return result, err
		}
		count, err := changed.RowsAffected()
		if err != nil {
			return result, err
		}
		if count != 1 {
			return result, ErrPublicationChanged
		}
	}
	raw, err = json.Marshal(pub)
	if err != nil {
		return result, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO station_publications(id,station_id,segment_id,story_id,data) VALUES(?,?,?,?,?)", pub.ID, stationID, segment.ID, story.ID, raw); err != nil {
		return result, err
	}
	show := domain.Show{ID: domain.Hash("creator-publication-show-v1", pub.ID), ChannelID: stationID, Hosts: channel.Hosts, CreatedAt: now.UTC(), Writer: "creator", Items: []domain.ShowItem{{Position: 0, SegmentID: segment.ID, StoryID: story.ID, Title: story.Title, Mode: "authored", BridgeAfter: []domain.Turn{}}}}
	raw, err = json.Marshal(show)
	if err != nil {
		return result, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO shows(id,channel_id,created_at,data) VALUES(?,?,?,?)", show.ID, stationID, now.UTC().Format(sqlTimeLayout), raw); err != nil {
		return result, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO show_segments(show_id,position,segment_id) VALUES(?,?,?)", show.ID, 0, segment.ID); err != nil {
		return result, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO creator_publish_operations(station_id,request_id,payload_hash,publication_id) VALUES(?,?,?,?)", stationID, request.RequestID, payloadHash, pub.ID); err != nil {
		return result, err
	}
	// Do not copy private title/context into shared operational events.
	if err = recordEvent(ctx, tx, domain.PipelineEvent{At: now, Kind: "creator_publication", StoryID: story.ID, SegmentID: segment.ID, ShowID: show.ID, Message: "Creator publication saved"}); err != nil {
		return result, err
	}
	result.Publication, result.Segment = pub, segment
	return result, tx.Commit()
}

func (s *Store) WithdrawPublication(ctx context.Context, stationID, id, actor string, admin bool, now time.Time) (domain.Publication, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.Publication{}, err
	}
	defer tx.Rollback()
	if _, err = creatorStation(ctx, tx, stationID, actor, admin, true); err != nil {
		return domain.Publication{}, err
	}
	value, err := publication(ctx, tx, stationID, id)
	if err != nil {
		return value, err
	}
	if value.WithdrawnAt.IsZero() {
		value.WithdrawnAt = now.UTC()
		if _, err = tx.ExecContext(ctx, "UPDATE station_publications SET withdrawn_at=? WHERE station_id=? AND id=? AND withdrawn_at IS NULL", now.UTC().Format(sqlTimeLayout), stationID, id); err != nil {
			return value, err
		}
	}
	return value, tx.Commit()
}
