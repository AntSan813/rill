package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
)

// Referenced publications need their own access check: a shared story can
// have another owner's private station publication in its operational history.
func (s *Store) VisiblePipelineEvents(ctx context.Context, events []domain.PipelineEvent, actor string) ([]domain.PipelineEvent, error) {
	stations, err := s.lineageVisibleStations(ctx, actor)
	if err != nil {
		return nil, err
	}
	return lineageVisibleEvents(ctx, s.db, events, actor, stations)
}

func lineageVisibleEvents(ctx context.Context, q querier, events []domain.PipelineEvent, actor string, stations map[string]domain.Channel) ([]domain.PipelineEvent, error) {
	segments, shows := map[string]bool{}, map[string]bool{}
	for _, event := range events {
		if event.SegmentID != "" {
			segments[event.SegmentID] = false
		}
		if event.ShowID != "" {
			shows[event.ShowID] = false
		}
	}
	showValues := []domain.Show{}
	if len(shows) > 0 {
		var err error
		showValues, err = many[domain.Show](ctx, q, `SELECT data FROM shows WHERE id IN (SELECT value FROM json_each(?))`, lineageJSONIDs(lineageMapIDs(shows)))
		if err != nil {
			return nil, err
		}
		for _, show := range showValues {
			for _, item := range show.Items {
				segments[item.SegmentID] = false
			}
		}
	}
	access, err := lineageSegmentAccess(ctx, q, lineageMapIDs(segments), actor, stations)
	if err != nil {
		return nil, err
	}
	for _, show := range showValues {
		_, allowed := stations[show.ChannelID]
		for _, item := range show.Items {
			if !access[item.SegmentID][show.ChannelID] {
				allowed = false
			}
		}
		shows[show.ID] = allowed
	}
	visible := make([]domain.PipelineEvent, 0, len(events))
	for _, event := range events {
		if event.SegmentID != "" && len(access[event.SegmentID]) == 0 || event.ShowID != "" && !shows[event.ShowID] {
			continue
		}
		visible = append(visible, event)
	}
	return visible, nil
}

func lineageAccessibleSegments(ctx context.Context, q querier, ids []string, actor string, stations map[string]domain.Channel) (map[string]bool, error) {
	access, err := lineageSegmentAccess(ctx, q, ids, actor, stations)
	if err != nil {
		return nil, err
	}
	visible := map[string]bool{}
	for segment, stations := range access {
		visible[segment] = len(stations) > 0
	}
	return visible, nil
}

func lineageSegmentAccess(ctx context.Context, q querier, ids []string, actor string, stations map[string]domain.Channel) (map[string]map[string]bool, error) {
	visible := map[string]map[string]bool{}
	if len(ids) == 0 {
		return visible, nil
	}
	if auth.IsOperator(ctx) {
		actor = ""
	}
	variants, err := many[domain.FrameVariant](ctx, q, `SELECT data FROM frame_variants WHERE segment_id IN (SELECT value FROM json_each(?))`, lineageJSONIDs(ids))
	if err != nil {
		return nil, err
	}
	bySegment := map[string]domain.FrameVariant{}
	coverageIDs := map[string]bool{}
	for _, variant := range variants {
		if variant.Explanation.Kind == domain.ExplanationFollowUp {
			bySegment[variant.SegmentID] = variant
			for _, baseline := range variant.Explanation.Baselines {
				coverageIDs[baseline.Coverage.ID()] = true
			}
		}
	}
	heard := map[string]bool{}
	if len(coverageIDs) > 0 {
		rows, err := q.QueryContext(ctx, `SELECT station_id,coverage_id FROM listener_completion_facts WHERE listener_id=? AND coverage_id IN (SELECT value FROM json_each(?))`, actor, lineageJSONIDs(lineageMapIDs(coverageIDs)))
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var station, coverage string
			if err = rows.Scan(&station, &coverage); err != nil {
				rows.Close()
				return nil, err
			}
			heard[station+"\x00"+coverage] = true
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	rows, err := q.QueryContext(ctx, `SELECT DISTINCT ss.segment_id,sh.channel_id,sp.data,sp.superseded_at,sp.withdrawn_at FROM show_segments ss JOIN shows sh ON sh.id=ss.show_id LEFT JOIN station_publications sp ON sp.station_id=sh.channel_id AND sp.segment_id=ss.segment_id WHERE ss.segment_id IN (SELECT value FROM json_each(?))`, lineageJSONIDs(ids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var segment, station string
		var raw []byte
		var superseded, withdrawn sql.NullString
		if err = rows.Scan(&segment, &station, &raw, &superseded, &withdrawn); err != nil {
			return nil, err
		}
		channel, ok := stations[station]
		if !ok {
			continue
		}
		if len(raw) > 0 {
			var publication domain.Publication
			if err = json.Unmarshal(raw, &publication); err != nil {
				return nil, err
			}
			if superseded.Valid {
				publication.SupersededAt, err = time.Parse(sqlTimeLayout, superseded.String)
				if err != nil {
					return nil, err
				}
			}
			if withdrawn.Valid {
				publication.WithdrawnAt, err = time.Parse(sqlTimeLayout, withdrawn.String)
				if err != nil {
					return nil, err
				}
			}
			if !domain.CanReadPublication(channel, publication, actor, true) {
				continue
			}
		}
		variant, followUp := bySegment[segment]
		if followUp {
			for _, baseline := range variant.Explanation.Baselines {
				if heard[station+"\x00"+baseline.Coverage.ID()] {
					if visible[segment] == nil {
						visible[segment] = map[string]bool{}
					}
					visible[segment][station] = true
				}
			}
		} else {
			if visible[segment] == nil {
				visible[segment] = map[string]bool{}
			}
			visible[segment][station] = true
		}
	}
	return visible, rows.Err()
}
