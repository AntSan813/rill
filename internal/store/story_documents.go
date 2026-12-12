package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/plans"
)

var (
	ErrStoryDocumentChanged          = errors.New("story document changed")
	ErrStoryDocumentOperationChanged = errors.New("story document request id reused with different payload")
	ErrDraftOperationChanged         = errors.New("creator draft request id reused with different payload")
)

// The reference library has no membership in acquired reports/stories, memory,
// station coverage or completion tables. Existing rows are never rewritten.
func (s *Store) ensureStoryDocumentSchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS creator_story_documents(
id TEXT PRIMARY KEY, owner_id TEXT NOT NULL,
origin_station_id TEXT NOT NULL REFERENCES channels(id), external_id TEXT NOT NULL,
revision INTEGER NOT NULL CHECK(revision>=1), data TEXT NOT NULL,
UNIQUE(owner_id,external_id));
CREATE INDEX IF NOT EXISTS creator_story_document_owner ON creator_story_documents(owner_id,origin_station_id);
CREATE TABLE IF NOT EXISTS creator_story_document_revisions(
document_id TEXT NOT NULL REFERENCES creator_story_documents(id), revision INTEGER NOT NULL CHECK(revision>=1),
data TEXT NOT NULL, PRIMARY KEY(document_id,revision));
CREATE TABLE IF NOT EXISTS creator_story_document_operations(
owner_id TEXT NOT NULL, request_id TEXT NOT NULL, payload_hash TEXT NOT NULL,
document_id TEXT NOT NULL, revision INTEGER NOT NULL,
PRIMARY KEY(owner_id,request_id),
FOREIGN KEY(document_id,revision) REFERENCES creator_story_document_revisions(document_id,revision));
CREATE TABLE IF NOT EXISTS creator_draft_operations(
station_id TEXT NOT NULL REFERENCES channels(id), request_id TEXT NOT NULL, payload_hash TEXT NOT NULL,
draft_id TEXT NOT NULL REFERENCES creator_drafts(id), revision INTEGER NOT NULL, data TEXT NOT NULL,
PRIMARY KEY(station_id,request_id));
CREATE UNIQUE INDEX IF NOT EXISTS creator_draft_external_identity
ON creator_drafts(station_id,json_extract(data,'$.external_id'))
WHERE coalesce(json_extract(data,'$.external_id'),'')<>'';`)
	return err
}

type StoryDocumentCreateRequest struct {
	OriginStationID string                      `json:"-"`
	ExternalID      string                      `json:"external_id"`
	RequestID       string                      `json:"request_id"`
	Content         domain.StoryDocumentContent `json:"content"`
}

type StoryDocumentSaveRequest struct {
	Revision  int                         `json:"revision"`
	RequestID string                      `json:"request_id"`
	Content   domain.StoryDocumentContent `json:"content"`
}

func validateCreatorClientKey(value, label string) error {
	if value == "" || len(value) > 128 || strings.TrimSpace(value) != value || strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return creatorValidation(fmt.Errorf("provide %s within 128 characters without surrounding whitespace or control characters", label))
	}
	return nil
}

func storyDocumentOwner(ownerID, actor string, admin bool) error {
	if ownerID == "" || ownerID == "system" || !admin && (actor == "" || actor != ownerID) {
		return ErrNotFound
	}
	return nil
}

func scanStoryDocument(row publicationScanner) (domain.StoryDocument, error) {
	var value domain.StoryDocument
	var raw []byte
	if err := row.Scan(&value.OwnerID, &raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return value, ErrNotFound
		}
		return value, err
	}
	err := json.Unmarshal(raw, &value)
	return value, err
}

func storyDocument(ctx context.Context, q querier, ownerID, id string) (domain.StoryDocument, error) {
	return scanStoryDocument(q.QueryRowContext(ctx, "SELECT owner_id,data FROM creator_story_documents WHERE owner_id=? AND id=?", ownerID, id))
}

func storyDocumentRevision(ctx context.Context, q querier, ownerID, id string, revision int) (domain.StoryDocument, error) {
	return scanStoryDocument(q.QueryRowContext(ctx, `SELECT d.owner_id,r.data FROM creator_story_document_revisions r
JOIN creator_story_documents d ON d.id=r.document_id WHERE d.owner_id=? AND d.id=? AND r.revision=?`, ownerID, id, revision))
}

func (s *Store) StoryDocument(ctx context.Context, ownerID, id, actor string, admin bool) (domain.StoryDocument, error) {
	if err := storyDocumentOwner(ownerID, actor, admin); err != nil {
		return domain.StoryDocument{}, err
	}
	return storyDocument(ctx, s.db, ownerID, id)
}

func (s *Store) StoryDocumentRevision(ctx context.Context, ownerID, id string, revision int, actor string, admin bool) (domain.StoryDocument, error) {
	if err := storyDocumentOwner(ownerID, actor, admin); err != nil {
		return domain.StoryDocument{}, err
	}
	return storyDocumentRevision(ctx, s.db, ownerID, id, revision)
}

func (s *Store) StoryDocuments(ctx context.Context, ownerID, actor string, admin bool) ([]domain.StoryDocument, error) {
	if err := storyDocumentOwner(ownerID, actor, admin); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, "SELECT owner_id,data FROM creator_story_documents WHERE owner_id=? ORDER BY rowid DESC", ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []domain.StoryDocument{}
	for rows.Next() {
		value, err := scanStoryDocument(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, value)
	}
	return result, rows.Err()
}

func storyDocumentRetry(ctx context.Context, tx *sql.Tx, ownerID, requestID, payloadHash string) (domain.StoryDocument, bool, error) {
	var priorHash, id string
	var revision int
	err := tx.QueryRowContext(ctx, "SELECT payload_hash,document_id,revision FROM creator_story_document_operations WHERE owner_id=? AND request_id=?", ownerID, requestID).Scan(&priorHash, &id, &revision)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.StoryDocument{}, false, nil
	}
	if err != nil {
		return domain.StoryDocument{}, true, err
	}
	if priorHash != payloadHash {
		return domain.StoryDocument{}, true, ErrStoryDocumentOperationChanged
	}
	value, err := storyDocumentRevision(ctx, tx, ownerID, id, revision)
	return value, true, err
}

func recordStoryDocumentRevision(ctx context.Context, tx *sql.Tx, value domain.StoryDocument, requestID, payloadHash string, raw []byte) error {
	if _, err := tx.ExecContext(ctx, "INSERT INTO creator_story_document_revisions(document_id,revision,data) VALUES(?,?,?)", value.ID, value.Revision, raw); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO creator_story_document_operations(owner_id,request_id,payload_hash,document_id,revision) VALUES(?,?,?,?,?)", value.OwnerID, requestID, payloadHash, value.ID, value.Revision)
	return err
}

func (s *Store) CreateStoryDocument(ctx context.Context, ownerID, actor string, admin bool, request StoryDocumentCreateRequest, now time.Time) (domain.StoryDocument, error) {
	var value domain.StoryDocument
	if err := storyDocumentOwner(ownerID, actor, admin); err != nil {
		return value, err
	}
	if err := validateCreatorClientKey(request.ExternalID, "an external story id"); err != nil {
		return value, err
	}
	if err := validateCreatorClientKey(request.RequestID, "a story request id"); err != nil {
		return value, err
	}
	content, err := domain.NormalizeStoryDocumentContent(request.Content)
	if err != nil {
		return value, creatorValidation(err)
	}
	request.Content = content
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return value, err
	}
	defer tx.Rollback()
	channel, err := creatorStation(ctx, tx, request.OriginStationID, actor, admin, true)
	if err != nil {
		return value, err
	}
	if channel.OwnerID != ownerID || !channel.ManualPublication() {
		return value, ErrNotFound
	}
	if err := checkCreatorCredential(ctx, tx, channel.ID, plans.WriteScripts, now); err != nil {
		return value, err
	}
	payloadHash := domain.JSONHash(struct {
		Kind      string
		StationID string
		Request   StoryDocumentCreateRequest
	}{"create", channel.ID, request})
	if prior, found, err := storyDocumentRetry(ctx, tx, ownerID, request.RequestID, payloadHash); found || err != nil {
		return prior, err
	}
	value = domain.StoryDocument{ID: domain.Hash("creator-story-document-v1", ownerID, request.ExternalID), OwnerID: ownerID, OriginStationID: channel.ID, ExternalID: request.ExternalID, Revision: 1, Content: content, CreatedAt: now.UTC(), UpdatedAt: now.UTC()}
	var exists int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM creator_story_documents WHERE owner_id=? AND external_id=?", ownerID, request.ExternalID).Scan(&exists); err != nil {
		return value, err
	}
	if exists != 0 {
		return value, ErrStoryDocumentChanged
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return value, err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO creator_story_documents(id,owner_id,origin_station_id,external_id,revision,data) VALUES(?,?,?,?,?,?)", value.ID, ownerID, channel.ID, value.ExternalID, value.Revision, raw); err != nil {
		return value, err
	}
	if err := recordStoryDocumentRevision(ctx, tx, value, request.RequestID, payloadHash, raw); err != nil {
		return value, err
	}
	return value, tx.Commit()
}

func (s *Store) SaveStoryDocument(ctx context.Context, ownerID, id, actor string, admin bool, request StoryDocumentSaveRequest, now time.Time) (domain.StoryDocument, error) {
	var value domain.StoryDocument
	if err := storyDocumentOwner(ownerID, actor, admin); err != nil {
		return value, err
	}
	if err := validateCreatorClientKey(request.RequestID, "a story request id"); err != nil {
		return value, err
	}
	content, err := domain.NormalizeStoryDocumentContent(request.Content)
	if err != nil {
		return value, creatorValidation(err)
	}
	request.Content = content
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return value, err
	}
	defer tx.Rollback()
	value, err = storyDocument(ctx, tx, ownerID, id)
	if err != nil {
		return value, err
	}
	if err := checkCreatorCredential(ctx, tx, value.OriginStationID, plans.WriteScripts, now); err != nil {
		return value, err
	}
	payloadHash := domain.JSONHash(struct {
		Kind    string
		ID      string
		Request StoryDocumentSaveRequest
	}{"save", id, request})
	if prior, found, err := storyDocumentRetry(ctx, tx, ownerID, request.RequestID, payloadHash); found || err != nil {
		return prior, err
	}
	if request.Revision < 1 || value.Revision != request.Revision {
		return value, ErrStoryDocumentChanged
	}
	value.Revision, value.Content, value.UpdatedAt = request.Revision+1, content, now.UTC()
	raw, err := json.Marshal(value)
	if err != nil {
		return value, err
	}
	result, err := tx.ExecContext(ctx, "UPDATE creator_story_documents SET revision=?,data=? WHERE owner_id=? AND id=? AND revision=?", value.Revision, raw, ownerID, id, request.Revision)
	if err != nil {
		return value, err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return value, err
	}
	if changed != 1 {
		return value, ErrStoryDocumentChanged
	}
	if err := recordStoryDocumentRevision(ctx, tx, value, request.RequestID, payloadHash, raw); err != nil {
		return value, err
	}
	return value, tx.Commit()
}

func creatorStoryDocuments(ctx context.Context, q querier, channel domain.Channel, references []domain.StoryDocumentReference) ([]domain.StoryDocument, error) {
	if err := checkCreatorDocumentScope(ctx, q, channel.ID, references); err != nil {
		return nil, err
	}
	result := []domain.StoryDocument{}
	for _, reference := range references {
		value, err := storyDocumentRevision(ctx, q, channel.OwnerID, reference.DocumentID, reference.Revision)
		if err != nil {
			return nil, err
		}
		result = append(result, value)
	}
	return result, nil
}

func draftStoryDocumentReferences(value domain.CreatorDraft) []domain.StoryDocumentReference {
	result := append([]domain.StoryDocumentReference{}, value.Content.StoryReferences...)
	for _, reference := range value.CopiedStoryReferences {
		result = append(result, domain.StoryDocumentReference{DocumentID: reference.ID, Revision: reference.Revision})
	}
	return result
}

func validateCreatorDraftStoryReferences(ctx context.Context, q querier, channel domain.Channel, value domain.CreatorDraft) error {
	refs := draftStoryDocumentReferences(value)
	if err := checkCreatorDocumentScope(ctx, q, channel.ID, refs); err != nil {
		return err
	}
	ids := map[string]bool{}
	for _, reference := range refs {
		ids[reference.DocumentID] = true
	}
	if len(ids) > 16 {
		return creatorValidation(fmt.Errorf("keep copied and selected story references within 16 distinct documents"))
	}
	return nil
}

func creatorStoryDocumentSnapshots(ctx context.Context, q querier, channel domain.Channel, draft domain.CreatorDraft, audience string) ([]domain.StoryDocumentSnapshot, error) {
	if err := validateCreatorDraftStoryReferences(ctx, q, channel, draft); err != nil {
		return nil, err
	}
	documents, err := creatorStoryDocuments(ctx, q, channel, draft.Content.StoryReferences)
	if err != nil {
		return nil, err
	}
	replacements := map[string]bool{}
	for _, value := range documents {
		replacements[value.ID] = true
	}
	result := []domain.StoryDocumentSnapshot{}
	for _, value := range draft.CopiedStoryReferences {
		if replacements[value.ID] {
			continue
		}
		if audience != "private" && draft.CopiedReferenceAudience != "community" {
			return nil, creatorValidation(fmt.Errorf("private copied story references cannot be shared with a wider publication audience"))
		}
		result = append(result, value)
	}
	for _, value := range documents {
		if audience != "private" && value.Content.Audience != "community" {
			return nil, creatorValidation(fmt.Errorf("a private story revision cannot be shared with a wider publication audience"))
		}
		result = append(result, domain.FreezeStoryDocument(value))
	}
	return result, nil
}
