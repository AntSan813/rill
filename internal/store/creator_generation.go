package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/usage"
)

var (
	ErrCreatorGenerationInvalid = errors.New("invalid creator generation request")
	ErrCreatorGenerationChanged = errors.New("creator generation request changed")
)

type CreatorGenerationInput struct {
	Generation domain.CreatorGeneration
	Channel    domain.Channel
	Document   domain.StoryDocument
	Scope      auth.CreatorGenerationScope
}

func (s *Store) ensureCreatorGenerationSchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS creator_draft_generations(
id TEXT PRIMARY KEY, station_id TEXT NOT NULL REFERENCES channels(id), owner_id TEXT NOT NULL,
account_id TEXT NOT NULL, credential_version INTEGER NOT NULL,
request_id TEXT NOT NULL, payload_hash TEXT NOT NULL, data TEXT NOT NULL,
channel_data TEXT NOT NULL, document_data TEXT NOT NULL, UNIQUE(station_id,request_id));
CREATE INDEX IF NOT EXISTS creator_generation_station ON creator_draft_generations(station_id);`)
	return err
}

// RecoverCreatorGenerations runs only on background-leadership acquisition.
// Request jobs can be owned by either serving process (including this one), so
// an unexpired durable job slot always protects its exact operation receipt.
func (s *Store) RecoverCreatorGenerations(ctx context.Context, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE creator_draft_generations SET data=json_set(data,'$.status','failed','$.updated_at',?,
'$.error',json('{"code":"generation_interrupted","message":"The service restarted before this operation completed. Review saved work before requesting a new generation."}'))
WHERE json_extract(data,'$.status')='running'
AND NOT EXISTS(SELECT 1 FROM production_capacity c WHERE c.kind='job'
AND c.station_id=creator_draft_generations.station_id AND c.resource_id=creator_draft_generations.id AND c.expires_at_ns>?)`, now.UTC().Format(time.RFC3339Nano), now.UnixNano())
	return err
}

// The same exact owner/account rule applies to browser and machine work.
// Administrator roles cannot nominate another owner or bypass their plan.
func creatorGenerationOwner(ctx context.Context, q querier, station, actor string, write bool, now time.Time) (domain.Channel, string, int, error) {
	channel, err := creatorStation(ctx, q, station, actor, false, true)
	if err != nil {
		return channel, "", 0, err
	}
	if !channel.ManualPublication() || channel.OwnerID == "" || channel.OwnerID == "system" {
		return channel, "", 0, ErrNotFound
	}
	capability := plans.Capability("")
	if write {
		capability = plans.NewProduction
	}
	if err := checkCreatorCredential(ctx, q, station, capability, now); err != nil {
		return channel, "", 0, err
	}
	principal, invited := auth.FromContext(ctx)
	if !invited {
		return channel, "", 0, nil
	}
	account, version, err := creatorTokenOwner(ctx, q, station, principal.AccountID, capability, now)
	if err == nil && (account.ListenerID != actor || principal.ListenerID != actor) {
		err = ErrNotFound
	}
	if err == nil && write {
		access, accessErr := accountAccess(ctx, q, account.AccountID, now)
		if accessErr != nil {
			err = accessErr
		} else if !access.Allows(plans.WriteScripts) {
			err = usage.Denied("plan_required")
		}
	}
	return channel, principal.AccountID, version, err
}

func generationRecord(ctx context.Context, q querier, station, id string) (CreatorGenerationInput, error) {
	var value CreatorGenerationInput
	var owner, account string
	var version int
	var raw, channel, document []byte
	err := q.QueryRowContext(ctx, "SELECT owner_id,account_id,credential_version,data,channel_data,document_data FROM creator_draft_generations WHERE station_id=? AND id=?", station, id).Scan(&owner, &account, &version, &raw, &channel, &document)
	if errors.Is(err, sql.ErrNoRows) {
		return value, ErrNotFound
	}
	if err != nil {
		return value, err
	}
	if err = json.Unmarshal(raw, &value.Generation); err == nil {
		err = json.Unmarshal(channel, &value.Channel)
	}
	if err == nil {
		err = json.Unmarshal(document, &value.Document)
	}
	value.Document.OwnerID = owner
	value.Scope = auth.CreatorGenerationScope{ID: id, AccountID: account, CredentialVersion: version, Actor: owner}
	if value.Generation.Draft != nil {
		value.Generation.Draft.OwnerID = owner
	}
	return value, err
}

func generationScope(ctx context.Context, q querier, input CreatorGenerationInput, channel domain.Channel) error {
	if input.Document.OwnerID != channel.OwnerID {
		return ErrNotFound
	}
	refs := []domain.StoryDocumentReference{{DocumentID: input.Generation.DocumentID, Revision: input.Generation.DocumentRevision}}
	if input.Generation.Draft != nil {
		refs = append(refs, draftStoryDocumentReferences(*input.Generation.Draft)...)
	}
	return checkCreatorDocumentScope(ctx, q, channel.ID, refs)
}

func (s *Store) CreatorGeneration(ctx context.Context, station, id, actor string, now time.Time) (domain.CreatorGeneration, error) {
	channel, _, _, err := creatorGenerationOwner(ctx, s.db, station, actor, false, now)
	if err != nil {
		return domain.CreatorGeneration{}, err
	}
	value, err := generationRecord(ctx, s.db, station, id)
	if err == nil {
		err = generationScope(ctx, s.db, value, channel)
	}
	return value.Generation, err
}

func (s *Store) CreatorGenerations(ctx context.Context, station, actor string, now time.Time) ([]domain.CreatorGeneration, error) {
	channel, _, _, err := creatorGenerationOwner(ctx, s.db, station, actor, false, now)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, "SELECT id FROM creator_draft_generations WHERE station_id=? ORDER BY rowid DESC LIMIT 20", station)
	if err != nil {
		return nil, err
	}
	ids := []string{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	values := []domain.CreatorGeneration{}
	for _, id := range ids {
		input, err := generationRecord(ctx, s.db, station, id)
		if err != nil {
			return nil, err
		}
		if err = generationScope(ctx, s.db, input, channel); err != nil {
			if errors.Is(err, ErrCreatorCredentialScope) {
				continue
			}
			return nil, err
		}
		values = append(values, input.Generation)
	}
	return values, nil
}

func validGenerationRequest(value domain.CreatorGenerationRequest) bool {
	return validateCreatorClientKey(value.RequestID, "generation request ID") == nil && validateCreatorClientKey(value.DocumentID, "document ID") == nil && value.DocumentRevision > 0 && value.SettingsVersion > 0
}

// The claim and pinned inputs commit before dispatch. A duplicate request is
// never re-dispatched, including an uncertain interrupted/failed operation.
func (s *Store) StartCreatorGeneration(ctx context.Context, station, actor string, request domain.CreatorGenerationRequest, now time.Time) (CreatorGenerationInput, bool, error) {
	var input CreatorGenerationInput
	if !validGenerationRequest(request) {
		return input, false, ErrCreatorGenerationInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return input, false, err
	}
	defer tx.Rollback()
	channel, account, version, err := creatorGenerationOwner(ctx, tx, station, actor, true, now)
	if err != nil {
		return input, false, err
	}
	id := domain.Hash("creator-generation-v1", station, request.RequestID)
	payload := domain.JSONHash(request)
	var priorHash string
	err = tx.QueryRowContext(ctx, "SELECT payload_hash FROM creator_draft_generations WHERE station_id=? AND id=?", station, id).Scan(&priorHash)
	if err == nil {
		if priorHash != payload {
			return input, false, ErrCreatorGenerationChanged
		}
		input, err = generationRecord(ctx, tx, station, id)
		if err == nil {
			err = generationScope(ctx, tx, input, channel)
		}
		return input, false, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return input, false, err
	}
	if channel.SettingsVersion != request.SettingsVersion {
		return input, false, ErrConflict
	}
	document, err := storyDocumentRevision(ctx, tx, channel.OwnerID, request.DocumentID, request.DocumentRevision)
	if err != nil {
		return input, false, err
	}
	if strings.TrimSpace(document.Content.Markdown) == "" {
		return input, false, ErrCreatorGenerationInvalid
	}
	input = CreatorGenerationInput{Channel: channel, Document: document, Scope: auth.CreatorGenerationScope{ID: id, AccountID: account, CredentialVersion: version, Actor: actor}}
	input.Generation = domain.CreatorGeneration{ID: id, StationID: station, RequestID: request.RequestID, Status: "running", DocumentID: document.ID, DocumentRevision: document.Revision, SettingsVersion: channel.SettingsVersion, CreatedAt: now.UTC(), UpdatedAt: now.UTC()}
	if err = generationScope(ctx, tx, input, channel); err != nil {
		return input, false, err
	}
	raw, err := json.Marshal(input.Generation)
	if err != nil {
		return input, false, err
	}
	channelRaw, err := json.Marshal(channel)
	if err != nil {
		return input, false, err
	}
	docRaw, err := json.Marshal(document)
	if err != nil {
		return input, false, err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO creator_draft_generations(id,station_id,owner_id,account_id,credential_version,request_id,payload_hash,data,channel_data,document_data) VALUES(?,?,?,?,?,?,?,?,?,?)", id, station, channel.OwnerID, account, version, request.RequestID, payload, raw, channelRaw, docRaw)
	if err != nil {
		return input, false, err
	}
	return input, true, tx.Commit()
}

// checkCreatorGeneration runs in the same transaction as each provider charge
// and once more before saving a result. A context cannot substitute new settings
// or a recovered account's newer credential epoch for the requesting identity.
func checkCreatorGeneration(ctx context.Context, q querier, station string, now time.Time) error {
	scope, ok := auth.CreatorGenerationFromContext(ctx)
	if !ok {
		return nil
	}
	input, err := generationRecord(ctx, q, station, scope.ID)
	if err != nil {
		return err
	}
	channel, account, version, err := creatorGenerationOwner(ctx, q, station, scope.Actor, true, now)
	if err != nil {
		return err
	}
	if account != scope.AccountID || version != scope.CredentialVersion || input.Scope.AccountID != account || input.Scope.CredentialVersion != version {
		return ErrCreatorCredential
	}
	if channel.SettingsVersion != input.Generation.SettingsVersion {
		return ErrConflict
	}
	if input.Generation.Status != "running" {
		return ErrCreatorGenerationChanged
	}
	return generationScope(ctx, q, input, channel)
}

func (s *Store) CheckCreatorGeneration(ctx context.Context, station string, now time.Time) error {
	return checkCreatorGeneration(ctx, s.db, station, now)
}

func (s *Store) CompleteCreatorGeneration(ctx context.Context, station, id string, content domain.CreatorContent, writer domain.ProviderInfo, now time.Time) (domain.CreatorGeneration, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.CreatorGeneration{}, err
	}
	defer tx.Rollback()
	if err = checkCreatorGeneration(ctx, tx, station, now); err != nil {
		return domain.CreatorGeneration{}, err
	}
	input, err := generationRecord(ctx, tx, station, id)
	if err != nil {
		return input.Generation, err
	}
	if scope, ok := auth.CreatorGenerationFromContext(ctx); !ok || scope.ID != id {
		return input.Generation, ErrCreatorCredential
	}
	if writer.Mode != "generated" {
		return input.Generation, ErrCreatorGenerationInvalid
	}
	content.StoryReferences = []domain.StoryDocumentReference{{DocumentID: input.Document.ID, Revision: input.Document.Revision}}
	draft, err := createCreatorDraft(ctx, tx, domain.CreatorDraft{ID: domain.Hash("creator-generated-draft-v1", station, id), StationID: station, Content: content}, input.Channel, input.Scope.Actor, false, now)
	if err != nil {
		return input.Generation, err
	}
	draft.Review, draft.SourceReview = "model-reviewed", "creator-authored-unverified"
	draft.Generation = &domain.CreatorGenerationProvenance{GenerationID: id, DocumentID: input.Document.ID, DocumentRevision: input.Document.Revision, SettingsVersion: input.Channel.SettingsVersion, Writer: writer, GeneratedAt: now.UTC()}
	if content.GeneratedLength != nil {
		length := *content.GeneratedLength
		draft.Generation.Length = &length
	}
	raw, err := json.Marshal(draft)
	if err != nil {
		return input.Generation, err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE creator_drafts SET data=? WHERE id=?", raw, draft.ID); err != nil {
		return input.Generation, err
	}
	input.Generation.Status, input.Generation.UpdatedAt, input.Generation.Draft = "succeeded", now.UTC(), &draft
	if err = saveGeneration(ctx, tx, input.Generation); err != nil {
		return input.Generation, err
	}
	return input.Generation, tx.Commit()
}

func saveGeneration(ctx context.Context, q interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, value domain.CreatorGeneration) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = q.ExecContext(ctx, "UPDATE creator_draft_generations SET data=? WHERE station_id=? AND id=?", raw, value.StationID, value.ID)
	return err
}

// Recording a failure discloses no private inputs and cannot create or edit a
// draft. It deliberately works after credential/access loss or job cancellation.
func (s *Store) FailCreatorGeneration(ctx context.Context, station, id string, failure domain.CreatorGenerationError, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	input, err := generationRecord(ctx, tx, station, id)
	if err != nil {
		return err
	}
	if input.Generation.Status != "running" {
		return nil
	}
	input.Generation.Status, input.Generation.Error, input.Generation.UpdatedAt = "failed", &failure, now.UTC()
	if err = saveGeneration(ctx, tx, input.Generation); err != nil {
		return err
	}
	return tx.Commit()
}
