package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/plans"
)

var (
	ErrStationProgrammingChanged          = errors.New("station programming changed")
	ErrStationProgrammingOperationChanged = errors.New("programming request id reused with different payload")
	ErrStationProgrammingInvalid          = errors.New("invalid station programming")
)

func (s *Store) ensureStationProgrammingSchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS station_programming(
station_id TEXT PRIMARY KEY REFERENCES channels(id), revision INTEGER NOT NULL CHECK(revision>=1), data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS station_programming_operations(
station_id TEXT NOT NULL REFERENCES channels(id), request_id TEXT NOT NULL,
payload_hash TEXT NOT NULL, data TEXT NOT NULL, PRIMARY KEY(station_id,request_id));`)
	return err
}

func stationProgramming(ctx context.Context, q querier, stationID string) (domain.StationProgramming, error) {
	value, err := one[domain.StationProgramming](q.QueryRowContext(ctx, "SELECT data FROM station_programming WHERE station_id=?", stationID))
	if errors.Is(err, ErrNotFound) {
		return domain.StationProgramming{StationID: stationID, Entries: []domain.StationProgrammingEntry{}}, nil
	}
	return value, err
}

// StationProgramming is an owner control read. Ordinary listener access is
// projected separately, without exposing the owner's complete override list.
func (s *Store) StationProgramming(ctx context.Context, stationID, actor string, admin bool) (domain.StationProgramming, error) {
	if _, err := programmingStation(ctx, s.db, stationID, actor, admin); err != nil {
		return domain.StationProgramming{}, err
	}
	value, err := stationProgramming(ctx, s.db, stationID)
	if err == nil {
		err = checkProgrammingDocumentScope(ctx, s.db, value)
	}
	return value, err
}

// StationProgrammingOverrides is a server-internal read for authorized
// candidate projection. It performs no publication, production or playback IO.
func (s *Store) StationProgrammingOverrides(ctx context.Context, stationID string) (domain.StationProgramming, error) {
	return stationProgramming(ctx, s.db, stationID)
}

func programmingStation(ctx context.Context, q querier, stationID, actor string, admin bool) (domain.Channel, error) {
	channel, err := creatorStation(ctx, q, stationID, actor, admin, true)
	if err != nil {
		return channel, err
	}
	if !channel.ManualPublication() || channel.OwnerID == "system" {
		return channel, fmt.Errorf("%w: programming requires an owned manual station", ErrStationProgrammingInvalid)
	}
	return channel, nil
}

func checkProgrammingPublicationScope(ctx context.Context, q querier, value domain.Publication) error {
	refs := make([]domain.StoryDocumentReference, 0, len(value.StoryReferences))
	for _, ref := range value.StoryReferences {
		refs = append(refs, domain.StoryDocumentReference{DocumentID: ref.ID, Revision: ref.Revision})
	}
	return checkCreatorDocumentScope(ctx, q, value.StationID, refs)
}

func checkProgrammingDocumentScope(ctx context.Context, q querier, value domain.StationProgramming) error {
	if _, scoped := auth.CreatorCredentialFromContext(ctx); !scoped {
		return nil
	}
	for _, entry := range value.Entries {
		pub, err := publication(ctx, q, value.StationID, entry.PublicationID)
		if err != nil {
			return err
		}
		if err := checkProgrammingPublicationScope(ctx, q, pub); err != nil {
			return err
		}
	}
	return nil
}

// ApplyStationProgramming atomically saves membership/order and an exact
// request receipt. Retries return their original result even after later edits;
// a reused request id cannot apply a different operation. Published content,
// station playout and completion records are never changed here.
func (s *Store) ApplyStationProgramming(ctx context.Context, stationID, actor string, admin bool, request domain.StationProgrammingRequest, now time.Time) (domain.StationProgramming, error) {
	var result domain.StationProgramming
	if err := request.Validate(); err != nil {
		return result, fmt.Errorf("%w: %v", ErrStationProgrammingInvalid, err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	channel, err := programmingStation(ctx, tx, stationID, actor, admin)
	if err != nil {
		return result, err
	}
	if err := checkCreatorCredential(ctx, tx, stationID, plans.PublishScripts, now); err != nil {
		return result, err
	}
	payloadHash := domain.JSONHash(request)
	var priorHash string
	var priorData []byte
	err = tx.QueryRowContext(ctx, "SELECT payload_hash,data FROM station_programming_operations WHERE station_id=? AND request_id=?", stationID, request.RequestID).Scan(&priorHash, &priorData)
	if err == nil {
		if priorHash != payloadHash {
			return result, ErrStationProgrammingOperationChanged
		}
		if err := json.Unmarshal(priorData, &result); err != nil {
			return result, err
		}
		if err := checkProgrammingDocumentScope(ctx, tx, result); err != nil {
			return result, err
		}
		return result, tx.Commit()
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return result, err
	}
	current, err := stationProgramming(ctx, tx, stationID)
	if err != nil {
		return result, err
	}
	if current.Revision != request.ExpectedRevision {
		return result, ErrStationProgrammingChanged
	}
	if request.Action != "reorder" {
		value, err := publication(ctx, tx, stationID, request.PublicationID)
		if err != nil {
			return result, err
		}
		if err := checkProgrammingPublicationScope(ctx, tx, value); err != nil {
			return result, err
		}
		// Removal can retain an old exact tombstone. Enqueue never bypasses
		// current-publication, audience, scope, age or future-date eligibility.
		if request.Action == "enqueue" && (!domain.PublicationEligible(channel, value, now) || !domain.CanReadPublication(channel, value, actor, admin)) {
			return result, fmt.Errorf("%w: enqueue requires a currently eligible station publication", ErrStationProgrammingInvalid)
		}
	}
	result, err = domain.PlanStationProgramming(current, request)
	if err != nil {
		return result, fmt.Errorf("%w: %v", ErrStationProgrammingInvalid, err)
	}
	if err := checkProgrammingDocumentScope(ctx, tx, result); err != nil {
		return result, err
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return result, err
	}
	if result.Revision != current.Revision {
		if current.Revision == 0 {
			_, err = tx.ExecContext(ctx, "INSERT INTO station_programming(station_id,revision,data) VALUES(?,?,?)", stationID, result.Revision, raw)
		} else {
			var changed sql.Result
			changed, err = tx.ExecContext(ctx, "UPDATE station_programming SET revision=?,data=? WHERE station_id=? AND revision=?", result.Revision, raw, stationID, current.Revision)
			if err == nil {
				var count int64
				count, err = changed.RowsAffected()
				if err == nil && count != 1 {
					return result, ErrStationProgrammingChanged
				}
			}
		}
		if err != nil {
			return result, err
		}
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO station_programming_operations(station_id,request_id,payload_hash,data) VALUES(?,?,?,?)", stationID, request.RequestID, payloadHash, raw); err != nil {
		return result, err
	}
	return result, tx.Commit()
}
