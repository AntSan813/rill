package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/AntSan813/rill/internal/analytics"
	"github.com/AntSan813/rill/internal/usage"
)

func analyticsAccounts(ctx context.Context, q querier, w analytics.Window) (analytics.Accounts, error) {
	value := analytics.Accounts{}
	err := q.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(SUM(status='active'),0),COALESCE(SUM(status='pending'),0),COALESCE(SUM(status='suspended'),0)
FROM accounts`).Scan(&value.Total, &value.Active, &value.Pending, &value.Suspended)
	if err != nil {
		return value, err
	}
	queries := []struct {
		query string
		args  []any
		out   *int
	}{
		{"SELECT COUNT(*) FROM account_traffic_flags WHERE test_traffic=1", nil, &value.SyntheticQACurrent},
		{"SELECT COUNT(DISTINCT account_id) FROM account_invitations WHERE accepted_at>=? AND accepted_at<=?", []any{w.From.Format(sqlTimeLayout), w.To.Format(sqlTimeLayout)}, &value.InvitationActivations},
		{"SELECT COUNT(*) FROM account_invitations WHERE created_at>=? AND created_at<=?", []any{w.From.Format(sqlTimeLayout), w.To.Format(sqlTimeLayout)}, &value.InvitationsIssued},
		{"SELECT COUNT(*) FROM account_grants WHERE revoked_at IS NULL AND starts_at<=? AND expires_at>?", []any{w.To.Format(sqlTimeLayout), w.To.Format(sqlTimeLayout)}, &value.ActiveGrants},
		{"SELECT COUNT(*) FROM account_grants WHERE revoked_at IS NULL AND expires_at<=?", []any{w.To.Format(sqlTimeLayout)}, &value.ExpiredGrants},
		{"SELECT COUNT(*) FROM account_grants WHERE revoked_at IS NOT NULL", nil, &value.RevokedGrants},
		{"SELECT COUNT(*) FROM account_actions WHERE action='grant_assign' AND at>=? AND at<=?", []any{w.From.Format(sqlTimeLayout), w.To.Format(sqlTimeLayout)}, &value.GrantsAssigned},
		{"SELECT COUNT(*) FROM account_actions WHERE action='grant_extend' AND at>=? AND at<=?", []any{w.From.Format(sqlTimeLayout), w.To.Format(sqlTimeLayout)}, &value.GrantsExtended},
		{"SELECT COUNT(*) FROM account_actions WHERE action='grant_revoke' AND at>=? AND at<=?", []any{w.From.Format(sqlTimeLayout), w.To.Format(sqlTimeLayout)}, &value.GrantsRevoked},
	}
	for _, query := range queries {
		if err = q.QueryRowContext(ctx, query.query, query.args...).Scan(query.out); err != nil {
			return value, err
		}
	}
	return value, nil
}

func analyticsOnboarding(ctx context.Context, q querier, w analytics.Window) ([]analytics.OnboardingFlow, error) {
	rows, err := q.QueryContext(ctx, "SELECT flow,listener_id,COALESCE(account_id,''),started_at,completed_at,started_test_traffic,completed_test_traffic FROM onboarding_progress")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []analytics.OnboardingEvent{}
	for rows.Next() {
		var value analytics.OnboardingEvent
		var started, completed sql.NullString
		var startedTest, completedTest sql.NullBool
		if err = rows.Scan(&value.Flow, &value.ListenerID, &value.AccountID, &started, &completed, &startedTest, &completedTest); err != nil {
			return nil, err
		}
		if started.Valid {
			value.StartedAt, err = time.Parse(sqlTimeLayout, started.String)
			if err != nil {
				return nil, err
			}
		}
		if completed.Valid {
			value.CompletedAt, err = time.Parse(sqlTimeLayout, completed.String)
			if err != nil {
				return nil, err
			}
		}
		if startedTest.Valid {
			atStart := startedTest.Bool
			value.StartedTest = &atStart
		}
		if completedTest.Valid {
			atCompletion := completedTest.Bool
			value.CompletedTest = &atCompletion
		}
		values = append(values, value)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return analytics.AggregateOnboarding(w, values), nil
}

func analyticsOwners(ctx context.Context, q querier) (map[string]string, error) {
	rows, err := q.QueryContext(ctx, "SELECT c.id,a.id FROM channels c JOIN accounts a ON a.listener_id=json_extract(c.data,'$.owner_id')")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := map[string]string{}
	for rows.Next() {
		var station, account string
		if err = rows.Scan(&station, &account); err != nil {
			return nil, err
		}
		values[station] = account
	}
	return values, rows.Err()
}

func analyticsOperational(ctx context.Context, q querier, w analytics.Window) (analytics.Operational, error) {
	value := analytics.Operational{Counts: map[string]int{}, RecentFailures: []analytics.Failure{}, ConcurrencyScope: "single_service_process"}
	for _, table := range []string{"channels", "sources", "topics", "articles", "stories", "segments", "shows", "station_publications"} {
		var count int
		if err := q.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(&count); err != nil {
			return value, err
		}
		value.Counts[table] = count
	}
	if err := q.QueryRowContext(ctx, "SELECT COUNT(*) FROM topic_sources WHERE COALESCE(json_extract(data,'$.error'),'')<>''").Scan(&value.ConnectionsWithErrors); err != nil {
		return value, err
	}
	if err := q.QueryRowContext(ctx, "SELECT COUNT(*) FROM feedback_reports WHERE status='open'").Scan(&value.OpenFeedback); err != nil {
		return value, err
	}
	rows, err := q.QueryContext(ctx, `SELECT json_extract(data,'$.started_at'),json_extract(data,'$.status') FROM fetch_runs
WHERE substr(json_extract(data,'$.started_at'),1,10)>=? AND substr(json_extract(data,'$.started_at'),1,10)<=?`, w.From.Format(time.DateOnly), w.To.Format(time.DateOnly))
	if err != nil {
		return value, err
	}
	for rows.Next() {
		var at, status string
		if err = rows.Scan(&at, &status); err != nil {
			rows.Close()
			return value, err
		}
		started, parseErr := time.Parse(time.RFC3339Nano, at)
		if parseErr != nil {
			rows.Close()
			return value, parseErr
		}
		if !w.Contains(started) {
			continue
		}
		value.SourceFetches++
		switch status {
		case "error":
			value.FailedFetches++
		case "fetching":
			value.UnfinishedFetches++
		case "superseded":
			value.SupersededFetches++
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return value, err
	}
	// Only known state codes and numeric event references leave the store.
	// Existing event messages can contain private source/provider error text.
	rows, err = q.QueryContext(ctx, `SELECT id,at,kind FROM pipeline_events WHERE at>=? AND at<=?
AND kind IN ('source_error','edition_failed','edition_blocked') ORDER BY at DESC,id DESC LIMIT 10`, w.From.Format(sqlTimeLayout), w.To.Format(sqlTimeLayout))
	if err != nil {
		return value, err
	}
	defer rows.Close()
	for rows.Next() {
		var failure analytics.Failure
		var at string
		if err = rows.Scan(&failure.EventID, &at, &failure.Code); err != nil {
			return value, err
		}
		failure.At, err = time.Parse(sqlTimeLayout, at)
		if err != nil {
			return value, err
		}
		value.RecentFailures = append(value.RecentFailures, failure)
	}
	return value, rows.Err()
}

func (s *Store) SystemAnalytics(ctx context.Context, days int, now time.Time) (analytics.SystemReport, error) {
	w, err := analytics.NewWindow(days, now)
	if err != nil {
		return analytics.SystemReport{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return analytics.SystemReport{}, err
	}
	defer tx.Rollback()
	value := analytics.SystemReport{Window: w, ReturningDefinition: analytics.ReturningDefinition,
		OnboardingDefinition: "First starts and first completions are independently counted in this period for each flow. QA classification is pinned at each event; completion counts are not a conversion rate and need not be a subset of this period's starts.",
		UsageDefinition:      "All recorded provider attempts including synthetic QA, retries, failures, canceled calls and unresolved reservations. Estimated USD sums known recorded estimates; unpriced attempts remain unknown. This is not an invoice or a spending ceiling.",
		References:           map[string]string{"pipeline": "/v1/admin/pipeline", "feedback": "/v1/admin/feedback?status=all", "usage": fmt.Sprintf("/v1/usage?days=%d", min(days, 30))},
	}
	activity, err := analyticsActivity(ctx, tx, "", w)
	if err != nil {
		return value, err
	}
	value.Audience = analytics.AggregateAudience(w, activity)
	value.Accounts, err = analyticsAccounts(ctx, tx, w)
	if err != nil {
		return value, err
	}
	value.Onboarding, err = analyticsOnboarding(ctx, tx, w)
	if err != nil {
		return value, err
	}
	pubs, unknown, err := analyticsPublications(ctx, tx, "")
	if err != nil {
		return value, err
	}
	owners, err := analyticsOwners(ctx, tx)
	if err != nil {
		return value, err
	}
	value.Publications = analytics.AggregatePublishers(w, pubs, unknown, owners)
	feedback, err := analyticsFeedback(ctx, tx, "", w)
	if err != nil {
		return value, err
	}
	value.Feedback = analytics.AggregateFeedback(w, feedback)
	events, err := analyticsUsage(ctx, tx, w)
	if err != nil {
		return value, err
	}
	value.Usage, value.DailyUsage = analytics.AggregateUsage(w, events)
	settings, err := one[usage.PricingSettings](tx.QueryRowContext(ctx, "SELECT data FROM usage_settings WHERE id=1"))
	if err != nil {
		return value, err
	}
	value.UsageTrackingStartedAt = settings.TrackingStartedAt
	err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM listener_history h WHERE h.completed_at>=? AND h.completed_at<=?
AND NOT EXISTS(SELECT 1 FROM listener_completion_facts f WHERE f.listener_id=h.listener_id AND f.segment_id=h.segment_id AND f.completed_at=h.completed_at)`, w.From.Format(sqlTimeLayout), w.To.Format(sqlTimeLayout)).Scan(&value.UnknownHistoricalCompletions)
	if err != nil {
		return value, err
	}
	value.Operational, err = analyticsOperational(ctx, tx, w)
	value.Operational.UsageRecordingFailures = s.UsageFailures()
	return value, err
}
