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

var ErrOnboardingPlanRequired = errors.New("station creation access required for onboarding")

// The additive schema records only explicit guidance actions. It does not infer
// first use from old accounts, station ownership or listening history.
func (s *Store) ensureOnboardingSchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS onboarding_progress(
listener_id TEXT NOT NULL, flow TEXT NOT NULL CHECK(flow IN ('listening','creation')),
account_id TEXT NOT NULL DEFAULT '', revision INTEGER NOT NULL CHECK(revision>=1),
status TEXT NOT NULL CHECK(status IN ('in_progress','dismissed','completed')),
started_at TEXT, dismissed_at TEXT, completed_at TEXT, updated_at TEXT NOT NULL,
started_test_traffic INTEGER CHECK(started_test_traffic IN (0,1)),
completed_test_traffic INTEGER CHECK(completed_test_traffic IN (0,1)),
data TEXT NOT NULL, PRIMARY KEY(listener_id,flow));
CREATE UNIQUE INDEX IF NOT EXISTS onboarding_account_flow ON onboarding_progress(account_id,flow) WHERE account_id<>'';
CREATE INDEX IF NOT EXISTS onboarding_start ON onboarding_progress(flow,started_at);
CREATE INDEX IF NOT EXISTS onboarding_completion ON onboarding_progress(flow,completed_at);`)
	return err
}

func onboarding(ctx context.Context, q querier, listener string, hosts []domain.Host) (domain.Onboarding, error) {
	result := domain.DefaultOnboarding(hosts)
	rows, err := q.QueryContext(ctx, "SELECT flow,data FROM onboarding_progress WHERE listener_id=?", listener)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var flow string
		var raw []byte
		if err = rows.Scan(&flow, &raw); err != nil {
			return result, err
		}
		if flow == domain.OnboardingListening {
			err = json.Unmarshal(raw, &result.Listening)
		} else {
			err = json.Unmarshal(raw, &result.Creation)
		}
		if err != nil {
			return result, err
		}
	}
	return result, rows.Err()
}

// Onboarding reads saved account guidance without creating a progress record.
// The listener ID is the stable account mapping, also usable in trusted local
// mode. An invited caller's path is checked by matchingListener at the boundary.
func (s *Store) Onboarding(ctx context.Context, listener string, hosts []domain.Host) (domain.Onboarding, error) {
	return onboarding(ctx, s.db, listener, hosts)
}

func onboardingTopicChoices(ctx context.Context, q querier, ids []string) error {
	values, err := many[domain.Topic](ctx, q, "SELECT data FROM topics")
	if err != nil {
		return err
	}
	available := map[string]bool{}
	for _, value := range values {
		available[value.ID] = value.Enabled
	}
	for _, id := range ids {
		if !available[id] {
			return fmt.Errorf("%w: choose an available topic", domain.ErrOnboardingInvalid)
		}
	}
	return nil
}

func onboardingCreationChoices(ctx context.Context, q querier, listener string, choices domain.CreationOnboardingChoices) error {
	if err := onboardingTopicChoices(ctx, q, choices.TopicIDs); err != nil {
		return err
	}
	sources, err := many[domain.Source](ctx, q, "SELECT data FROM sources")
	if err != nil {
		return err
	}
	available := map[string]bool{}
	for _, source := range sources {
		available[source.ID] = domain.SourceUsable(source, listener)
	}
	for _, id := range choices.SourceIDs {
		if !available[id] {
			return fmt.Errorf("%w: choose an available source", domain.ErrOnboardingInvalid)
		}
	}
	if choices.StationID == "" {
		return nil
	}
	if _, err = creatorStation(ctx, q, choices.StationID, listener, false, true); err != nil {
		return err
	}
	if choices.DraftID != "" {
		draft, err := creatorDraft(ctx, q, choices.StationID, choices.DraftID)
		if err != nil {
			return err
		}
		if draft.OwnerID != listener {
			return ErrNotFound
		}
	}
	return nil
}

func onboardingDate(value *time.Time) any {
	if value == nil {
		return nil
	}
	return value.UTC().Format(sqlTimeLayout)
}

// SaveOnboarding serializes the capability, ownership and revision checks with
// one flow's write. Another device cannot replace newer choices, and completing
// one flow leaves the other flow's revision untouched.
func (s *Store) SaveOnboarding(ctx context.Context, listener, accountID, flow string, input domain.OnboardingUpdate, hosts []domain.Host, now time.Time) (domain.Onboarding, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.Onboarding{}, err
	}
	defer tx.Rollback()
	current, err := onboarding(ctx, tx, listener, hosts)
	if err != nil {
		return current, err
	}
	if accountID != "" {
		account, err := accountRecord(ctx, tx, accountID)
		if err != nil {
			return current, err
		}
		if !account.Active || account.ListenerID != listener {
			return current, auth.ErrUnauthorized
		}
		if flow == domain.OnboardingCreation && input.Action != "dismiss" {
			access, err := accountAccess(ctx, tx, accountID, now)
			if err != nil {
				return current, err
			}
			if !access.Allows(plans.CreateStations) {
				return current, ErrOnboardingPlanRequired
			}
		}
	}
	next, err := domain.TransitionOnboarding(current, flow, input, now)
	if err != nil {
		return current, err
	}
	if domain.JSONHash(next) == domain.JSONHash(current) {
		return current, nil
	}
	if flow == domain.OnboardingListening && (input.Listening != nil || input.Action == "complete") {
		if err = onboardingTopicChoices(ctx, tx, next.Listening.Choices.TopicIDs); err != nil {
			return current, err
		}
		if station := next.Listening.Choices.StationID; station != "" {
			if _, err = creatorStation(ctx, tx, station, listener, false, false); err != nil {
				return current, err
			}
		}
	}
	if flow == domain.OnboardingCreation && (input.Creation != nil || input.Action == "complete") {
		if err = onboardingCreationChoices(ctx, tx, listener, next.Creation.Choices); err != nil {
			return current, err
		}
	}
	var before, progress domain.OnboardingProgress
	var value any
	if flow == domain.OnboardingListening {
		before, progress, value = current.Listening.OnboardingProgress, next.Listening.OnboardingProgress, next.Listening
	} else {
		before, progress, value = current.Creation.OnboardingProgress, next.Creation.OnboardingProgress, next.Creation
	}
	var storedAccount string
	var startTest, completionTest sql.NullBool
	err = tx.QueryRowContext(ctx, "SELECT account_id,started_test_traffic,completed_test_traffic FROM onboarding_progress WHERE listener_id=? AND flow=?", listener, flow).Scan(&storedAccount, &startTest, &completionTest)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return current, err
	}
	if storedAccount != "" && accountID != "" && storedAccount != accountID {
		return current, auth.ErrUnauthorized
	}
	if accountID != "" {
		storedAccount = accountID
		if before.StartedAt == nil && progress.StartedAt != nil || before.CompletedAt == nil && progress.CompletedAt != nil {
			testTraffic, err := accountTestTraffic(ctx, tx, accountID)
			if err != nil {
				return current, err
			}
			if before.StartedAt == nil && progress.StartedAt != nil {
				startTest = sql.NullBool{Bool: testTraffic, Valid: true}
			}
			if before.CompletedAt == nil && progress.CompletedAt != nil {
				completionTest = sql.NullBool{Bool: testTraffic, Valid: true}
			}
		}
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return current, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO onboarding_progress(listener_id,flow,account_id,revision,status,started_at,dismissed_at,completed_at,updated_at,started_test_traffic,completed_test_traffic,data)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(listener_id,flow) DO UPDATE SET
account_id=excluded.account_id,revision=excluded.revision,status=excluded.status,
started_at=excluded.started_at,dismissed_at=excluded.dismissed_at,completed_at=excluded.completed_at,
updated_at=excluded.updated_at,started_test_traffic=excluded.started_test_traffic,
completed_test_traffic=excluded.completed_test_traffic,data=excluded.data`,
		listener, flow, storedAccount, progress.Revision, progress.Status, onboardingDate(progress.StartedAt), onboardingDate(progress.DismissedAt), onboardingDate(progress.CompletedAt), onboardingDate(progress.UpdatedAt), startTest, completionTest, raw)
	if err != nil {
		return current, err
	}
	return next, tx.Commit()
}
