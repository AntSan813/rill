package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/AntSan813/rill/internal/analytics"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/usage"
)

// Reads share one SQLite snapshot. Only provenance columns and aggregates
// cross this boundary; analytics never selects report text or source settings.
func analyticsActivity(ctx context.Context, q querier, station string, w analytics.Window) ([]analytics.Activity, error) {
	rows, err := q.QueryContext(ctx, `SELECT s.listener_id,COALESCE(s.account_id,''),COALESCE(s.station_id,''),a.segment_id,a.day,a.listened_ms,s.test_traffic,
COALESCE(json_extract(c.data,'$.owner_id'),'system') FROM listener_activity a
JOIN listener_sessions s ON s.listener_id=a.listener_id AND s.session_id=a.session_id
LEFT JOIN channels c ON c.id=s.station_id WHERE (?='' OR s.station_id=?) AND a.day>=? AND a.day<=? AND s.started_at<=?`,
		station, station, w.From.Format(time.DateOnly), w.To.Format(time.DateOnly), w.To.Format(sqlTimeLayout))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []analytics.Activity{}
	for rows.Next() {
		var value analytics.Activity
		if err = rows.Scan(&value.ListenerID, &value.AccountID, &value.StationID, &value.SegmentID, &value.Day, &value.ListenedMS, &value.TestTraffic, &value.OwnerID); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}

func analyticsPublications(ctx context.Context, q querier, station string) ([]analytics.Publication, bool, error) {
	rows, err := q.QueryContext(ctx, `SELECT p.station_id,p.id,p.segment_id,p.story_id,
COALESCE(NULLIF(json_extract(p.data,'$.coverage_development'),0),json_extract(p.data,'$.development'),0),
COALESCE(json_extract(p.data,'$.treatment_epoch'),0),COALESCE(json_extract(p.data,'$.correction_epoch'),0),json_extract(p.data,'$.published_at'),COALESCE(json_extract(s.data,'$.title'),'')
FROM station_publications p JOIN segments s ON s.id=p.segment_id WHERE (?='' OR p.station_id=?)`, station, station)
	if err != nil {
		return nil, false, err
	}
	values := []analytics.Publication{}
	for rows.Next() {
		var value analytics.Publication
		var at string
		if err = rows.Scan(&value.StationID, &value.PublicationID, &value.SegmentID, &value.Coverage.StoryID, &value.Coverage.Development, &value.Coverage.TreatmentEpoch, &value.Coverage.CorrectionEpoch, &at, &value.Title); err != nil {
			rows.Close()
			return nil, false, err
		}
		value.Coverage.StationID = value.StationID
		value.PublishedAt, err = time.Parse(time.RFC3339Nano, at)
		if err != nil {
			rows.Close()
			return nil, false, err
		}
		value.Verified = value.Coverage.Valid()
		values = append(values, value)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, false, err
	}
	rows, err = q.QueryContext(ctx, "SELECT c.data,COALESCE(json_extract(s.data,'$.title'),'') FROM station_segment_coverage c JOIN segments s ON s.id=c.segment_id WHERE (?='' OR c.station_id=?)", station, station)
	if err != nil {
		return nil, false, err
	}
	for rows.Next() {
		var association domain.StationCoverage
		var raw []byte
		var title string
		if err = rows.Scan(&raw, &title); err != nil {
			rows.Close()
			return nil, false, err
		}
		if err = json.Unmarshal(raw, &association); err != nil {
			rows.Close()
			return nil, false, err
		}
		if association.Provenance == domain.CoverageCreator {
			continue
		}
		verified := association.Provenance == domain.CoverageAutomatic && association.Coverage.Valid() && association.Coverage.StationID == association.StationID && !association.AssociatedAt.IsZero()
		values = append(values, analytics.Publication{StationID: association.StationID, PublicationID: association.PublicationID, SegmentID: association.SegmentID, Title: title, Coverage: association.Coverage, PublishedAt: association.AssociatedAt, Verified: verified})
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, false, err
	}
	var unknown bool
	err = q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM show_segments ss JOIN shows sh ON sh.id=ss.show_id
WHERE (?='' OR sh.channel_id=?)
AND NOT EXISTS(SELECT 1 FROM station_publications p WHERE p.station_id=sh.channel_id AND p.segment_id=ss.segment_id)
AND NOT EXISTS(SELECT 1 FROM station_segment_coverage c WHERE c.station_id=sh.channel_id AND c.segment_id=ss.segment_id AND json_extract(c.data,'$.provenance')=?))`, station, station, domain.CoverageAutomatic).Scan(&unknown)
	return values, unknown, err
}

func analyticsCompletions(ctx context.Context, q querier, station string, w analytics.Window) ([]analytics.Completion, error) {
	rows, err := q.QueryContext(ctx, `SELECT f.listener_id,COALESCE(f.account_id,''),f.station_id,f.publication_id,f.completed_at,f.test_traffic,
COALESCE(json_extract(c.data,'$.owner_id'),'system') FROM listener_completion_facts f
LEFT JOIN channels c ON c.id=f.station_id WHERE (?='' OR f.station_id=?) AND f.completed_at>=? AND f.completed_at<=?`, station, station, w.From.Format(sqlTimeLayout), w.To.Format(sqlTimeLayout))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []analytics.Completion{}
	for rows.Next() {
		var value analytics.Completion
		var at string
		if err = rows.Scan(&value.ListenerID, &value.AccountID, &value.StationID, &value.PublicationID, &at, &value.TestTraffic, &value.OwnerID); err != nil {
			return nil, err
		}
		value.CompletedAt, err = time.Parse(sqlTimeLayout, at)
		if err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}

func analyticsFeedback(ctx context.Context, q querier, station string, w analytics.Window) ([]analytics.Feedback, error) {
	rows, err := q.QueryContext(ctx, `SELECT station_id,COALESCE(json_extract(data,'$.publication_id'),''),segment_id,
json_extract(data,'$.category'),status,created_at FROM feedback_reports
WHERE (?='' OR station_id=?) AND created_at>=? AND created_at<=?`, station, station, w.From.Format(sqlTimeLayout), w.To.Format(sqlTimeLayout))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []analytics.Feedback{}
	for rows.Next() {
		var value analytics.Feedback
		var at string
		if err = rows.Scan(&value.StationID, &value.PublicationID, &value.SegmentID, &value.Category, &value.Status, &at); err != nil {
			return nil, err
		}
		value.CreatedAt, err = time.Parse(sqlTimeLayout, at)
		if err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}

func (s *Store) OwnerAnalytics(ctx context.Context, stationID, actor string, admin bool, days int, now time.Time) (analytics.OwnerReport, error) {
	w, err := analytics.NewWindow(days, now)
	if err != nil {
		return analytics.OwnerReport{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return analytics.OwnerReport{}, err
	}
	defer tx.Rollback()
	channel, err := creatorStation(ctx, tx, stationID, actor, admin, false)
	if err != nil {
		return analytics.OwnerReport{}, err
	}
	if !admin && (actor == "" || channel.OwnerID == "system" || channel.OwnerID != actor) {
		return analytics.OwnerReport{}, ErrOwnerRequired
	}
	activity, err := analyticsActivity(ctx, tx, stationID, w)
	if err != nil {
		return analytics.OwnerReport{}, err
	}
	pubs, unknown, err := analyticsPublications(ctx, tx, stationID)
	if err != nil {
		return analytics.OwnerReport{}, err
	}
	completions, err := analyticsCompletions(ctx, tx, stationID, w)
	if err != nil {
		return analytics.OwnerReport{}, err
	}
	feedback, err := analyticsFeedback(ctx, tx, stationID, w)
	if err != nil {
		return analytics.OwnerReport{}, err
	}
	audience := analytics.AggregateAudience(w, activity)
	publication := analytics.AggregatePublications(w, pubs, unknown, activity, completions, feedback, 20)
	value := analytics.OwnerReport{
		OwnerInsights: domain.OwnerInsights{StationID: stationID, Days: days, From: w.From, To: w.To,
			AuthenticatedListeners: audience.Real.Listeners, ListenedMS: audience.Real.ListenedMS, ListeningMinutes: audience.Real.ListeningMinutes,
			PublishedTreatments: publication.PublishedTreatments, AudienceAttributionComplete: audience.AttributionComplete, PublicationLineageComplete: publication.LineageComplete},
		AsOf: w.AsOf, TimeZone: w.TimeZone, ReturningListeners: audience.Real.ReturningListeners, ReturningDefinition: analytics.ReturningDefinition,
		Daily:    audience.Daily,
		Coverage: publication.Coverage, Publications: publication.Publications, CoverageTotal: publication.CoverageTotal, PublicationsTotal: publication.PublicationsTotal,
		PerformanceLimit: publication.PerformanceLimit, UnmappedListenedMS: publication.UnmappedListenedMS,
		Feedback:              analytics.AggregateFeedback(w, feedback),
		PerformanceDefinition: "Positive audible time excludes owner and pinned QA sessions. Completed occurrences use exact accepted publication receipts; legacy segment-only completions are not reassigned. Feedback includes all reporters because historical reports have no pinned traffic classification.",
	}
	if !publication.LineageComplete {
		value.PublicationIncompleteReason = "legacy_automatic_lineage_unknown"
	}
	return value, nil
}

func analyticsUsage(ctx context.Context, q querier, w analytics.Window) ([]usage.Event, error) {
	return many[usage.Event](ctx, q, "SELECT data FROM usage_events WHERE at>=? AND at<=? ORDER BY at,id", w.From.Format(sqlTimeLayout), w.To.Format(sqlTimeLayout))
}
