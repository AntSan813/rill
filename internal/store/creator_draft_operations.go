package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/plans"
)

func draftOperationRetry(ctx context.Context, tx *sql.Tx, channel domain.Channel, requestID, payloadHash string) (domain.CreatorDraft, bool, error) {
	var priorHash string
	var raw []byte
	err := tx.QueryRowContext(ctx, "SELECT payload_hash,data FROM creator_draft_operations WHERE station_id=? AND request_id=?", channel.ID, requestID).Scan(&priorHash, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.CreatorDraft{}, false, nil
	}
	if err != nil {
		return domain.CreatorDraft{}, true, err
	}
	if priorHash != payloadHash {
		return domain.CreatorDraft{}, true, ErrDraftOperationChanged
	}
	var value domain.CreatorDraft
	if err := json.Unmarshal(raw, &value); err != nil {
		return value, true, err
	}
	value.OwnerID = channel.OwnerID
	if _, err := creatorStoryDocuments(ctx, tx, channel, value.Content.StoryReferences); err != nil {
		return domain.CreatorDraft{}, true, err
	}
	if err := validateCreatorDraftStoryReferences(ctx, tx, channel, value); err != nil {
		return domain.CreatorDraft{}, true, err
	}
	return value, true, nil
}

func recordDraftOperation(ctx context.Context, tx *sql.Tx, value domain.CreatorDraft, requestID, payloadHash string) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO creator_draft_operations(station_id,request_id,payload_hash,draft_id,revision,data) VALUES(?,?,?,?,?,?)", value.StationID, requestID, payloadHash, value.ID, value.Revision, raw)
	return err
}

// CreateCreatorDraftWithRequest gives an upstream factory a stable identity and
// an exact receipt, while retaining the existing authoring/publication path.
func (s *Store) CreateCreatorDraftWithRequest(ctx context.Context, value domain.CreatorDraft, actor string, admin bool, externalID, requestID string, now time.Time) (domain.CreatorDraft, error) {
	if err := validateCreatorClientKey(externalID, "an external draft id"); err != nil {
		return value, err
	}
	if err := validateCreatorClientKey(requestID, "a draft request id"); err != nil {
		return value, err
	}
	content, err := domain.NormalizeCreatorContent(value.Content)
	if err != nil {
		return value, creatorValidation(err)
	}
	value.Content = content
	value.ID, value.ExternalID = domain.Hash("creator-draft-external-v1", value.StationID, externalID), externalID
	payloadHash := domain.JSONHash(struct {
		Kind          string
		ExternalID    string
		FromSegmentID string
		Content       domain.CreatorContent
	}{"create", externalID, value.FromSegmentID, content})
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
	if prior, found, err := draftOperationRetry(ctx, tx, channel, requestID, payloadHash); found || err != nil {
		return prior, err
	}
	var exists int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM creator_drafts WHERE station_id=? AND json_extract(data,'$.external_id')=?", channel.ID, externalID).Scan(&exists); err != nil {
		return value, err
	}
	if exists != 0 {
		return value, ErrDraftChanged
	}
	value, err = createCreatorDraft(ctx, tx, value, channel, actor, admin, now)
	if err != nil {
		return value, err
	}
	if err := recordDraftOperation(ctx, tx, value, requestID, payloadHash); err != nil {
		return value, err
	}
	return value, tx.Commit()
}

func (s *Store) SaveCreatorDraftWithRequest(ctx context.Context, stationID, id, actor string, admin bool, expected int, content domain.CreatorContent, requestID string, now time.Time) (domain.CreatorDraft, error) {
	var value domain.CreatorDraft
	if err := validateCreatorClientKey(requestID, "a draft request id"); err != nil {
		return value, err
	}
	content, err := domain.NormalizeCreatorContent(content)
	if err != nil {
		return value, creatorValidation(err)
	}
	payloadHash := domain.JSONHash(struct {
		Kind     string
		ID       string
		Revision int
		Content  domain.CreatorContent
	}{"save", id, expected, content})
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return value, err
	}
	defer tx.Rollback()
	channel, err := creatorStation(ctx, tx, stationID, actor, admin, true)
	if err != nil {
		return value, err
	}
	if err := checkCreatorCredential(ctx, tx, stationID, plans.WriteScripts, now); err != nil {
		return value, err
	}
	value, err = creatorDraft(ctx, tx, stationID, id)
	if err != nil {
		return value, err
	}
	if _, err := creatorStoryDocuments(ctx, tx, channel, value.Content.StoryReferences); err != nil {
		return value, err
	}
	if err := validateCreatorDraftStoryReferences(ctx, tx, channel, value); err != nil {
		return value, err
	}
	if prior, found, err := draftOperationRetry(ctx, tx, channel, requestID, payloadHash); found || err != nil {
		return prior, err
	}
	value, err = saveCreatorDraft(ctx, tx, channel, id, expected, content, now)
	if err != nil {
		return value, err
	}
	if err := recordDraftOperation(ctx, tx, value, requestID, payloadHash); err != nil {
		return value, err
	}
	return value, tx.Commit()
}
