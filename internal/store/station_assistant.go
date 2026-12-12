package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/usage"
	"strings"
	"time"
)

var ErrStationSetupInvalid = errors.New("invalid station setup request")
var ErrStationSetupChanged = errors.New("station setup request changed")

type StationSetupInput struct {
	Suggestion   domain.StationSetupSuggestion
	Channel      domain.Channel
	Sources      []domain.Source
	Topics       []domain.Topic
	Scope        auth.StationAssistantScope
	FundingStart time.Time
	FundingEnd   time.Time
}

func (s *Store) ensureStationAssistantSchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS station_setup_suggestions(id TEXT PRIMARY KEY,station_id TEXT NOT NULL REFERENCES channels(id),request_id TEXT NOT NULL,payload_hash TEXT NOT NULL,data TEXT NOT NULL,input_data TEXT NOT NULL,UNIQUE(station_id,request_id));`)
	return err
}
func (s *Store) RecoverStationSuggestions(ctx context.Context, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE station_setup_suggestions SET data=json_set(data,'$.status','failed','$.updated_at',?,'$.error',json('{"code":"generation_interrupted","message":"The service restarted before suggestions finished. Request new suggestions deliberately."}')) WHERE json_extract(data,'$.status')='running'
AND NOT EXISTS(SELECT 1 FROM production_capacity c WHERE c.kind='job'
AND c.station_id=station_setup_suggestions.station_id AND c.resource_id=station_setup_suggestions.id AND c.expires_at_ns>?)`, now.UTC().Format(time.RFC3339Nano), now.UnixNano())
	return err
}
func stationAssistantOwner(ctx context.Context, q querier, station, actor string, write bool, now time.Time) (domain.Channel, string, int, error) {
	if _, machine := auth.CreatorCredentialFromContext(ctx); machine {
		return domain.Channel{}, "", 0, ErrNotFound
	}
	channel, account, version, err := creatorGenerationOwner(ctx, q, station, actor, write, now)
	if err == nil && write && account != "" {
		access, e := accountAccess(ctx, q, account, now)
		if e != nil {
			err = e
		} else if !access.Allows(plans.CreateStations) {
			err = usage.Denied("plan_required")
		}
	}
	return channel, account, version, err
}
func stationSuggestionRecord(ctx context.Context, q querier, station, id string) (StationSetupInput, error) {
	var input StationSetupInput
	var data, raw []byte
	err := q.QueryRowContext(ctx, "SELECT data,input_data FROM station_setup_suggestions WHERE station_id=? AND id=?", station, id).Scan(&data, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return input, ErrNotFound
	}
	if err != nil {
		return input, err
	}
	if err = json.Unmarshal(raw, &input); err == nil {
		err = json.Unmarshal(data, &input.Suggestion)
	}
	return input, err
}
func (s *Store) StationSuggestion(ctx context.Context, station, id, actor string, now time.Time) (domain.StationSetupSuggestion, error) {
	if _, _, _, err := stationAssistantOwner(ctx, s.db, station, actor, false, now); err != nil {
		return domain.StationSetupSuggestion{}, err
	}
	input, err := stationSuggestionRecord(ctx, s.db, station, id)
	return input.Suggestion, err
}
func (s *Store) StationSuggestions(ctx context.Context, station, actor string, now time.Time) ([]domain.StationSetupSuggestion, error) {
	if _, _, _, err := stationAssistantOwner(ctx, s.db, station, actor, false, now); err != nil {
		return nil, err
	}
	return many[domain.StationSetupSuggestion](ctx, s.db, "SELECT data FROM station_setup_suggestions WHERE station_id=? ORDER BY rowid DESC LIMIT 10", station)
}
func (s *Store) StartStationSuggestion(ctx context.Context, station, actor string, request domain.StationSetupRequest, writer domain.ProviderInfo, now time.Time) (StationSetupInput, bool, error) {
	var input StationSetupInput
	if validateCreatorClientKey(request.RequestID, "request ID") != nil || request.SettingsVersion < 1 || strings.TrimSpace(request.Prompt) == "" || len([]rune(request.Prompt)) > 2000 {
		return input, false, ErrStationSetupInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return input, false, err
	}
	defer tx.Rollback()
	channel, account, epoch, err := stationAssistantOwner(ctx, tx, station, actor, true, now)
	if err != nil {
		return input, false, err
	}
	id := domain.Hash("station-setup-v1", station, request.RequestID)
	hash := domain.JSONHash(request)
	var prior string
	err = tx.QueryRowContext(ctx, "SELECT payload_hash FROM station_setup_suggestions WHERE id=?", id).Scan(&prior)
	if err == nil {
		if prior != hash {
			return input, false, ErrStationSetupChanged
		}
		input, err = stationSuggestionRecord(ctx, tx, station, id)
		return input, false, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return input, false, err
	}
	if channel.SettingsVersion != request.SettingsVersion {
		return input, false, ErrConflict
	}
	input = StationSetupInput{Channel: channel, Sources: []domain.Source{}, Topics: []domain.Topic{}, Scope: auth.StationAssistantScope{ID: id, Actor: actor, AccountID: account, CredentialVersion: epoch}}
	if channel.SourceMode == domain.SourcesCatalog {
		sources, e := many[domain.Source](ctx, tx, "SELECT data FROM sources ORDER BY id")
		if e != nil {
			return input, false, e
		}
		topics, e := many[domain.Topic](ctx, tx, "SELECT data FROM topics ORDER BY id")
		if e != nil {
			return input, false, e
		}
		for _, source := range sources {
			if domain.SourceUsable(source, actor) {
				input.Sources = append(input.Sources, source)
			}
		}
		for _, topic := range topics {
			if topic.Enabled {
				input.Topics = append(input.Topics, topic)
			}
		}
	}
	policy, err := one[usage.ProductionPolicy](tx.QueryRowContext(ctx, "SELECT data FROM production_policy WHERE id=1"))
	if err != nil {
		return input, false, err
	}
	if policy.Limits == nil {
		return input, false, usage.Denied("production_unconfigured")
	}
	input.FundingStart, input.FundingEnd = policy.Window(now)
	input.Suggestion = domain.StationSetupSuggestion{ID: id, StationID: station, StationSetupRequest: request, Status: "running", Writer: writer, CreatedAt: now.UTC(), UpdatedAt: now.UTC()}
	data, _ := json.Marshal(input.Suggestion)
	raw, err := json.Marshal(input)
	if err != nil {
		return input, false, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO station_setup_suggestions VALUES(?,?,?,?,?,?)", id, station, request.RequestID, hash, data, raw); err != nil {
		return input, false, err
	}
	return input, true, tx.Commit()
}

// This check runs inside reservation, result persistence and explicit settings
// application transactions. No attempt can substitute current credentials.
func checkStationSuggestion(ctx context.Context, q querier, station string, now time.Time) error {
	scope, ok := auth.StationAssistantFromContext(ctx)
	if !ok {
		return nil
	}
	input, err := stationSuggestionRecord(ctx, q, station, scope.ID)
	if err != nil {
		return err
	}
	channel, account, epoch, err := stationAssistantOwner(ctx, q, station, scope.Actor, true, now)
	if err != nil {
		return err
	}
	if account != scope.AccountID || epoch != scope.CredentialVersion || input.Scope.AccountID != account || input.Scope.CredentialVersion != epoch {
		return ErrCreatorCredential
	}
	if channel.SettingsVersion != input.Suggestion.SettingsVersion || channel.SourceMode != input.Channel.SourceMode || channel.OwnerID != input.Channel.OwnerID {
		return ErrConflict
	}
	expected := "running"
	if scope.Applying {
		expected = "succeeded"
	}
	if input.Suggestion.Status != expected {
		return ErrStationSetupChanged
	}
	for _, source := range input.Sources {
		live, e := one[domain.Source](q.QueryRowContext(ctx, "SELECT data FROM sources WHERE id=?", source.ID))
		if e != nil {
			return e
		}
		if !domain.SourceUsable(live, channel.OwnerID) || live.Version != source.Version {
			return ErrConflict
		}
	}
	for _, topic := range input.Topics {
		live, e := one[domain.Topic](q.QueryRowContext(ctx, "SELECT data FROM topics WHERE id=?", topic.ID))
		if e != nil {
			return e
		}
		if !live.Enabled || live.Version != topic.Version {
			return ErrConflict
		}
	}
	return nil
}
func (s *Store) CheckStationSuggestion(ctx context.Context, station string, now time.Time) error {
	return checkStationSuggestion(ctx, s.db, station, now)
}
func (s *Store) StationSuggestionApplication(ctx context.Context, station, id, actor string, now time.Time) (StationSetupInput, error) {
	_, _, _, err := stationAssistantOwner(ctx, s.db, station, actor, true, now)
	if err != nil {
		return StationSetupInput{}, err
	}
	return stationSuggestionRecord(ctx, s.db, station, id)
}
func (s *Store) CompleteStationSuggestion(ctx context.Context, station, id string, proposal domain.StationSetupProposal, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = checkStationSuggestion(ctx, tx, station, now); err != nil {
		return err
	}
	input, err := stationSuggestionRecord(ctx, tx, station, id)
	if err != nil {
		return err
	}
	if scope, ok := auth.StationAssistantFromContext(ctx); !ok || scope.ID != id {
		return ErrStationSetupChanged
	}
	// The writer no longer proposes duration. Pin the saved legacy value so a
	// previous binary can still validate this record after rollback.
	proposal.MaxSegmentSeconds = input.Channel.CurationSettings().MaxSegmentSeconds
	if err = domain.ValidateStationSetupProposal(proposal, input.Channel, input.Sources, input.Topics); err != nil {
		return ErrStationSetupInvalid
	}
	input.Suggestion.Status = "succeeded"
	input.Suggestion.Proposal = &proposal
	input.Suggestion.UpdatedAt = now.UTC()
	raw, err := json.Marshal(input.Suggestion)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE station_setup_suggestions SET data=? WHERE id=?", raw, id); err != nil {
		return err
	}
	return tx.Commit()
}
func (s *Store) FailStationSuggestion(ctx context.Context, station, id string, failure domain.CreatorGenerationError, now time.Time) error {
	input, err := stationSuggestionRecord(ctx, s.db, station, id)
	if err != nil {
		return err
	}
	if input.Suggestion.Status != "running" {
		return nil
	}
	input.Suggestion.Status = "failed"
	input.Suggestion.Error = &failure
	input.Suggestion.UpdatedAt = now.UTC()
	raw, err := json.Marshal(input.Suggestion)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, "UPDATE station_setup_suggestions SET data=? WHERE id=? AND json_extract(data,'$.status')='running'", raw, id)
	return err
}

func guardStationSuggestionSave(ctx context.Context, q querier, value domain.Channel, expected int) error {
	scope, ok := auth.StationAssistantFromContext(ctx)
	if !ok {
		return nil
	}
	if !scope.Applying {
		return ErrStationSetupChanged
	}
	if err := checkStationSuggestion(ctx, q, value.ID, value.UpdatedAt); err != nil {
		return err
	}
	input, err := stationSuggestionRecord(ctx, q, value.ID, scope.ID)
	if err != nil {
		return err
	}
	pinned := input.Channel
	if expected != pinned.SettingsVersion || value.OwnerID != pinned.OwnerID || value.Visibility != pinned.Visibility || value.SourceMode != pinned.SourceMode || value.PublicationMode != pinned.PublicationMode || domain.JSONHash(value.Hosts) != domain.JSONHash(pinned.Hosts) {
		return ErrConflict
	}
	policy := value.CurationSettings()
	proposal := domain.StationSetupProposal{Name: value.Name, Description: value.Description, SourceIDs: value.SourceIDs, TopicIDs: value.TopicIDs, AllowedFormats: policy.AllowedFormats, PreferredDepth: policy.PreferredDepth}
	proposal.Brief = &value.Brief
	if err = domain.ValidateStationSetupProposal(proposal, pinned, input.Sources, input.Topics); err != nil {
		return ErrStationSetupInvalid
	}
	return nil
}

// A pending helper cannot consume replacement funding after its original
// window closes. Already admitted results and free application remain usable.
func checkStationSuggestionFunding(ctx context.Context, q querier, station string, now time.Time) error {
	scope, ok := auth.StationAssistantFromContext(ctx)
	if !ok || scope.Applying {
		return nil
	}
	input, err := stationSuggestionRecord(ctx, q, station, scope.ID)
	if err != nil {
		return err
	}
	policy, err := one[usage.ProductionPolicy](q.QueryRowContext(ctx, "SELECT data FROM production_policy WHERE id=1"))
	if err != nil {
		return err
	}
	start, end := policy.Window(now)
	if start.IsZero() || !start.Equal(input.FundingStart) || !end.Equal(input.FundingEnd) || now.Before(input.FundingStart) || !now.Before(input.FundingEnd) {
		return usage.Denied("production_period_inactive")
	}
	return nil
}
