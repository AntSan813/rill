package store

import (
	"context"
	"encoding/json"
	"github.com/AntSan813/rill/internal/auth"
	"sort"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/usage"
)

const MissingSegmentLengthReason = "Not recorded for stories written before October 15"

type LineageItem struct {
	ID     string    `json:"id"`
	Title  string    `json:"title"`
	Status string    `json:"status"`
	At     time.Time `json:"at,omitzero"`
}
type LineageEvidence struct {
	FeedSummary   string                 `json:"feed_summary"`
	FullerCapture *domain.FullerEvidence `json:"fuller_capture,omitempty"`
	Used          string                 `json:"used"`
	Text          string                 `json:"text"`
	Note          string                 `json:"note"`
}
type LineageArticleDetail struct {
	Report   domain.Article             `json:"report"`
	Versions []ReportVersion            `json:"versions"`
	Sources  []domain.Source            `json:"sources"`
	Topics   []domain.Topic             `json:"topics"`
	StoryID  string                     `json:"story_id,omitempty"`
	Matching *domain.StoryMatchDecision `json:"matching,omitempty"`
	Reason   string                     `json:"reason,omitempty"`
	Evidence LineageEvidence            `json:"evidence"`
}
type LineageSourceDetail struct {
	Source   domain.Source     `json:"source"`
	Articles []LineageItem     `json:"articles"`
	Fetches  []domain.FetchRun `json:"fetches"`
}
type LineageJudgment struct {
	StationName string               `json:"station_name"`
	StationID   string               `json:"station_id"`
	State       string               `json:"state"`
	Judgment    domain.StoryJudgment `json:"judgment"`
}
type LineageStoryDetail struct {
	Story     domain.Story                `json:"story"`
	Versions  []domain.Story              `json:"versions"`
	Articles  []domain.Article            `json:"articles"`
	Matching  []domain.StoryMatchDecision `json:"matching"`
	Judgments []LineageJudgment           `json:"judgments"`
	Segments  []LineageItem               `json:"segments"`
}
type LineagePublication struct {
	ID        string    `json:"id"`
	SegmentID string    `json:"segment_id,omitempty"`
	StoryID   string    `json:"story_id,omitempty"`
	At        time.Time `json:"at"`
}
type LineageStationDetail struct {
	Station      domain.Channel       `json:"station"`
	Publications []LineagePublication `json:"publications"`
}
type LineageSegmentStation struct {
	ID               string               `json:"id"`
	Name             string               `json:"name"`
	Publications     []LineagePublication `json:"publications"`
	SelectionReasons []string             `json:"selection_reasons"`
}
type LineageListening struct {
	Listeners         *int   `json:"listeners"`
	Completions       *int   `json:"completions"`
	ListenedMS        *int64 `json:"listened_ms"`
	LegacyCompletions int    `json:"legacy_completions"`
	Note              string `json:"note"`
}
type LineageStageModel struct {
	Scope               string   `json:"scope"`
	ResourceID          string   `json:"resource_id"`
	Stage               string   `json:"stage"`
	Provider            string   `json:"provider"`
	Model               string   `json:"model"`
	Attempts            int      `json:"attempts"`
	EstimatedUSD        *float64 `json:"estimated_usd"`
	UnknownCostAttempts int      `json:"unknown_cost_attempts"`
}
type LineageCost struct {
	EstimatedUSD        *float64 `json:"estimated_usd"`
	UnknownCostAttempts int      `json:"unknown_cost_attempts"`
	Attempts            int      `json:"attempts"`
	Note                string   `json:"note"`
}
type LineageSegmentDetail struct {
	Script           domain.Segment          `json:"script"`
	Format           string                  `json:"format"`
	Length           json.RawMessage         `json:"length"`
	LengthReason     string                  `json:"length_reason"`
	Stations         []LineageSegmentStation `json:"stations"`
	Listening        LineageListening        `json:"listening"`
	Models           []LineageStageModel     `json:"models"`
	Cost             LineageCost             `json:"cost"`
	SelectionReasons []string                `json:"selection_reasons"`
}
type LineageDetail struct {
	Kind    string                 `json:"kind"`
	ID      string                 `json:"id"`
	Label   string                 `json:"label"`
	Status  string                 `json:"status"`
	Source  *LineageSourceDetail   `json:"source,omitempty"`
	Article *LineageArticleDetail  `json:"article,omitempty"`
	Story   *LineageStoryDetail    `json:"story,omitempty"`
	Segment *LineageSegmentDetail  `json:"segment,omitempty"`
	Station *LineageStationDetail  `json:"station,omitempty"`
	Events  []domain.PipelineEvent `json:"events"`
}

func (s *Store) lineageVisibleStations(ctx context.Context, actor string) (map[string]domain.Channel, error) {
	if auth.IsOperator(ctx) {
		actor = ""
	}
	values, err := many[domain.Channel](ctx, s.db, "SELECT data FROM channels")
	if err != nil {
		return nil, err
	}
	visible := map[string]domain.Channel{}
	for _, station := range values {
		if station.DeletedAt == nil && !station.HiddenFrom(actor) {
			visible[station.ID] = stationDefaults(station)
		}
	}
	return visible, nil
}

func lineageVisibleStory(ctx context.Context, q querier, story domain.Story, actor string) bool {
	if !domain.AcquisitionScopeUsable(story.AcquisitionScope, actor) {
		return false
	}
	if story.ChannelID == "" {
		return domain.SharedReporting(story)
	}
	station, err := creatorStation(ctx, q, story.ChannelID, actor, true, false)
	return err == nil && station.DeletedAt == nil
}

// PipelineNode reads existing receipts and immutable publication evidence. It
// never consults a model or tries to repair an absent historical record.
func (s *Store) PipelineNode(ctx context.Context, kind, id, actor string) (LineageDetail, error) {
	out := LineageDetail{Kind: kind, ID: id, Status: "waiting", Events: []domain.PipelineEvent{}}
	switch kind {
	case "source":
		source, err := s.Source(ctx, id)
		if err != nil {
			return out, err
		}
		if !domain.SourceVisible(source, actor) {
			return out, ErrNotFound
		}
		out.Label = source.Name
		out.Status = "active"
		if !source.Enabled {
			out.Status = "paused"
		}
		v := LineageSourceDetail{Source: source, Articles: []LineageItem{}, Fetches: []domain.FetchRun{}}
		reports, err := many[domain.Article](ctx, s.db, `SELECT a.data FROM articles a JOIN source_reports sr ON sr.report_id=a.id WHERE sr.source_id=? ORDER BY a.rowid DESC LIMIT 200`, id)
		if err != nil {
			return out, err
		}
		for _, a := range reports {
			if !domain.AcquisitionScopeUsable(a.AcquisitionScope, actor) {
				continue
			}
			v.Articles = append(v.Articles, LineageItem{ID: a.ID, Title: a.Title, Status: "received", At: a.RetrievedAt})
		}
		v.Fetches, err = many[domain.FetchRun](ctx, s.db, "SELECT data FROM fetch_runs WHERE source_id=? ORDER BY id DESC LIMIT 40", id)
		if err != nil {
			return out, err
		}
		out.Events, err = s.Events(ctx, "", id, 80)
		if err != nil {
			return out, err
		}
		out.Source = &v
	case "article":
		detail, err := s.Report(ctx, id)
		if err != nil {
			return out, err
		}
		if !domain.AcquisitionScopeUsable(detail.Report.AcquisitionScope, actor) {
			return out, ErrNotFound
		}
		v := LineageArticleDetail{Report: detail.Report, Versions: detail.Versions, Sources: []domain.Source{}, Topics: detail.Topics, StoryID: detail.StoryID, Matching: detail.Matching}
		for _, source := range detail.Sources {
			if domain.SourceVisible(source, actor) {
				v.Sources = append(v.Sources, source)
			}
		}
		v.Evidence = LineageEvidence{FeedSummary: detail.Report.Excerpt, FullerCapture: detail.Report.FullerEvidence, Used: "feed_summary", Text: detail.Report.Excerpt, Note: "Stored source text. Historical prompts may have used a bounded excerpt and the saved capture together."}
		if capture := detail.Report.FullerEvidence; capture != nil && capture.HasText() && capture.Text != "" {
			v.Evidence.Used = "fuller_capture"
			v.Evidence.Text = capture.Text
		}
		rows, err := s.db.QueryContext(ctx, `SELECT id,data FROM pipeline_events WHERE json_extract(data,'$.report_id')=? ORDER BY id DESC LIMIT 80`, id)
		if err != nil {
			return out, err
		}
		for rows.Next() {
			var e domain.PipelineEvent
			var raw []byte
			if err = rows.Scan(&e.ID, &raw); err != nil {
				rows.Close()
				return out, err
			}
			eventID := e.ID
			if err = json.Unmarshal(raw, &e); err != nil {
				rows.Close()
				return out, err
			}
			e.ID = eventID
			if e.Kind == "report_unclassified" && v.StoryID == "" && v.Reason == "" {
				v.Reason = e.Message
			}
			out.Events = append(out.Events, e)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return out, err
		}
		out.Label = detail.Report.Title
		out.Status = "waiting"
		if v.StoryID != "" {
			out.Status = "grouped"
		} else if v.Reason != "" {
			out.Status = "ignored"
		}
		out.Article = &v
	case "story":
		story, err := s.Story(ctx, id)
		if err != nil {
			return out, err
		}
		if !lineageVisibleStory(ctx, s.db, story, actor) {
			return out, ErrNotFound
		}
		v := LineageStoryDetail{Story: story, Articles: story.Sources, Matching: []domain.StoryMatchDecision{}, Judgments: []LineageJudgment{}, Segments: []LineageItem{}}
		v.Versions, err = s.Versions(ctx, id)
		if err != nil {
			return out, err
		}
		reportIDs := []string{}
		for _, article := range story.Sources {
			if domain.AcquisitionScopeUsable(article.AcquisitionScope, actor) {
				reportIDs = append(reportIDs, article.ID)
			}
		}
		v.Matching, err = many[domain.StoryMatchDecision](ctx, s.db, "SELECT data FROM story_match_decisions WHERE article_id IN (SELECT value FROM json_each(?)) ORDER BY article_id", lineageJSONIDs(reportIDs))
		if err != nil {
			return out, err
		}
		visibleStations, err := s.lineageVisibleStations(ctx, actor)
		if err != nil {
			return out, err
		}
		rows, err := s.db.QueryContext(ctx, "SELECT station_id,state,data FROM story_judgments WHERE story_id=? ORDER BY rowid DESC LIMIT 100", id)
		if err != nil {
			return out, err
		}
		for rows.Next() {
			var j LineageJudgment
			var raw []byte
			if err = rows.Scan(&j.StationID, &j.State, &raw); err != nil {
				rows.Close()
				return out, err
			}
			if err = json.Unmarshal(raw, &j.Judgment); err != nil {
				rows.Close()
				return out, err
			}
			if station, visible := visibleStations[j.StationID]; visible {
				j.StationName = station.Name
				v.Judgments = append(v.Judgments, j)
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return out, err
		}
		segments, err := s.StorySegments(ctx, id)
		if err != nil {
			return out, err
		}
		segmentIDs := []string{}
		for _, segment := range segments {
			segmentIDs = append(segmentIDs, segment.ID)
		}
		accessible, err := lineageAccessibleSegments(ctx, s.db, segmentIDs, actor, visibleStations)
		if err != nil {
			return out, err
		}
		for _, segment := range segments {
			if accessible[segment.ID] {
				v.Segments = append(v.Segments, LineageItem{ID: segment.ID, Title: segment.Title, Status: "aired", At: segment.CreatedAt})
			}
		}
		out.Label = story.Title
		if len(v.Segments) > 0 {
			out.Status = "aired"
		}
		out.Events, err = s.Events(ctx, id, "", 80)
		if err != nil {
			return out, err
		}
		out.Events, err = lineageVisibleEvents(ctx, s.db, out.Events, actor, visibleStations)
		if err != nil {
			return out, err
		}
		out.Story = &v
	case "segment":
		segment, err := s.Segment(ctx, id)
		if err != nil {
			return out, err
		}
		visibleStations, err := s.lineageVisibleStations(ctx, actor)
		if err != nil {
			return out, err
		}
		accessible, err := lineageAccessibleSegments(ctx, s.db, []string{id}, actor, visibleStations)
		if err != nil {
			return out, err
		}
		if !accessible[id] {
			return out, ErrNotFound
		}
		v, err := s.lineageSegmentDetail(ctx, segment, actor, visibleStations)
		if err != nil {
			return out, err
		}
		out.Label = segment.Title
		out.Status = "aired"
		out.Segment = &v
		events, err := s.Events(ctx, segment.StoryID, "", 100)
		if err != nil {
			return out, err
		}
		for _, e := range events {
			if e.SegmentID == id {
				out.Events = append(out.Events, e)
			}
		}
		out.Events, err = lineageVisibleEvents(ctx, s.db, out.Events, actor, visibleStations)
		if err != nil {
			return out, err
		}
	case "station":
		station, err := creatorStation(ctx, s.db, id, actor, true, false)
		if err != nil {
			return out, err
		}
		v := LineageStationDetail{Station: station, Publications: []LineagePublication{}}
		publications, err := s.lineagePublications(ctx, "", id)
		if err != nil {
			return out, err
		}
		for _, p := range publications {
			v.Publications = append(v.Publications, p.publication)
		}
		out.Label = station.Name
		out.Station = &v
		if len(v.Publications) > 0 {
			out.Status = "aired"
		}
	default:
		return out, ErrNotFound
	}
	return out, nil
}

type lineagePublicationRow struct {
	station     string
	publication LineagePublication
	selection   []string
}

func (s *Store) lineagePublications(ctx context.Context, segment, station string) ([]lineagePublicationRow, error) {
	where := []string{}
	args := []any{}
	if segment != "" {
		where = append(where, "ss.segment_id=?")
		args = append(args, segment)
	}
	if station != "" {
		where = append(where, "sh.channel_id=?")
		args = append(args, station)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT sh.channel_id,sh.data,ss.segment_id,g.story_id,coalesce(sp.id,sc.publication_id,''),coalesce(json_extract(sp.data,'$.published_at'),sc.associated_at,sh.created_at)
FROM shows sh JOIN show_segments ss ON ss.show_id=sh.id JOIN segments g ON g.id=ss.segment_id
LEFT JOIN station_publications sp ON sp.station_id=sh.channel_id AND sp.segment_id=g.id
LEFT JOIN station_segment_coverage sc ON sc.station_id=sh.channel_id AND sc.segment_id=g.id
WHERE `+strings.Join(where, " AND ")+` ORDER BY sh.created_at DESC,sh.id LIMIT 1000`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []lineagePublicationRow{}
	indexes := map[string]int{}
	for rows.Next() {
		var v lineagePublicationRow
		var raw []byte
		var show domain.Show
		var at string
		if err = rows.Scan(&v.station, &raw, &v.publication.SegmentID, &v.publication.StoryID, &v.publication.ID, &at); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &show); err != nil {
			return nil, err
		}
		if v.publication.ID == "" {
			v.publication.ID = domain.AutomaticPublicationID(v.station, v.publication.SegmentID)
		}
		v.publication.At, err = time.Parse(time.RFC3339Nano, at)
		if err != nil {
			return nil, err
		}
		v.selection = []string{}
		for _, item := range show.Items {
			if item.SegmentID == v.publication.SegmentID && item.Selection != nil {
				v.selection = append(v.selection, item.Selection.Reasons...)
			}
		}
		key := v.station + "\x00" + v.publication.ID
		if index, exists := indexes[key]; exists {
			if v.publication.At.Before(out[index].publication.At) {
				out[index].publication.At = v.publication.At
			}
			out[index].selection = domain.Unique(append(out[index].selection, v.selection...))
		} else {
			indexes[key] = len(out)
			out = append(out, v)
		}
	}
	return out, rows.Err()
}

func (s *Store) lineageSegmentDetail(ctx context.Context, segment domain.Segment, actor string, visibleStations map[string]domain.Channel) (LineageSegmentDetail, error) {
	v := LineageSegmentDetail{Script: segment, Format: segment.Format, Length: json.RawMessage("null"), LengthReason: MissingSegmentLengthReason, Stations: []LineageSegmentStation{}, Models: []LineageStageModel{}, SelectionReasons: []string{}}
	if v.Format == "" {
		v.Format = "Not recorded"
	}
	var raw []byte
	if err := s.db.QueryRowContext(ctx, "SELECT data FROM segments WHERE id=?", segment.ID).Scan(&raw); err != nil {
		return v, err
	}
	var stored struct {
		Length json.RawMessage `json:"length"`
	}
	if err := json.Unmarshal(raw, &stored); err != nil {
		return v, err
	}
	if len(stored.Length) > 0 && string(stored.Length) != "null" {
		v.Length = stored.Length
		var record struct {
			Reason string `json:"reason"`
		}
		if err := json.Unmarshal(v.Length, &record); err != nil {
			return v, err
		}
		if record.Reason != "" {
			v.LengthReason = record.Reason
		}
	}
	publications, err := s.lineagePublications(ctx, segment.ID, "")
	if err != nil {
		return v, err
	}
	stationIndexes := map[string]int{}
	for _, p := range publications {
		channel, ok := visibleStations[p.station]
		if !ok {
			continue
		}
		index, ok := stationIndexes[p.station]
		if !ok {
			index = len(v.Stations)
			stationIndexes[p.station] = index
			v.Stations = append(v.Stations, LineageSegmentStation{ID: channel.ID, Name: channel.Name, Publications: []LineagePublication{}, SelectionReasons: []string{}})
		}
		v.Stations[index].Publications = append(v.Stations[index].Publications, p.publication)
		v.Stations[index].SelectionReasons = domain.Unique(append(v.Stations[index].SelectionReasons, p.selection...))
		v.SelectionReasons = domain.Unique(append(v.SelectionReasons, p.selection...))
	}
	sort.Slice(v.Stations, func(i, j int) bool { return v.Stations[i].ID < v.Stations[j].ID })
	v.Listening, err = s.lineageListening(ctx, segment.ID, visibleStations)
	if err != nil {
		return v, err
	}
	events, err := many[usage.Event](ctx, s.db, `SELECT data FROM usage_events WHERE json_extract(data,'$.resource_id') IN (?,?) ORDER BY id`, segment.ID, segment.StoryID)
	if err != nil {
		return v, err
	}
	stages := map[string]int{}
	var total float64
	known := 0
	for _, event := range events {
		// A resource may have been used on another private station; current access
		// governs even operational metadata, not just transcript content.
		if event.StationID != "" {
			if _, visible := visibleStations[event.StationID]; !visible {
				continue
			}
		}
		scope := "segment"
		if event.ResourceID != segment.ID {
			scope = "story"
		}
		key := scope + "\x00" + event.Stage + "\x00" + event.Provider + "\x00" + event.Model
		index, ok := stages[key]
		if !ok {
			index = len(v.Models)
			stages[key] = index
			v.Models = append(v.Models, LineageStageModel{Scope: scope, ResourceID: event.ResourceID, Stage: event.Stage, Provider: event.Provider, Model: event.Model})
		}
		row := &v.Models[index]
		row.Attempts++
		if scope == "segment" {
			v.Cost.Attempts++
		}
		if event.EstimatedUSD == nil {
			row.UnknownCostAttempts++
			if scope == "segment" {
				v.Cost.UnknownCostAttempts++
			}
		} else {
			if scope == "segment" {
				known++
				total += *event.EstimatedUSD
			}
			if row.EstimatedUSD == nil {
				row.EstimatedUSD = new(float64)
			}
			*row.EstimatedUSD += *event.EstimatedUSD
		}
	}
	if known > 0 {
		v.Cost.EstimatedUSD = &total
	}
	v.Cost.Note = "Recorded estimates for this segment's exact resource only; models marked story describe the complete shared writing/review history, whose attempts and costs are not attributable to one segment. Unknown costs remain separate."
	sort.Slice(v.Models, func(i, j int) bool {
		a, b := v.Models[i], v.Models[j]
		return a.Scope+"\x00"+a.Stage+"\x00"+a.Provider+"\x00"+a.Model < b.Scope+"\x00"+b.Stage+"\x00"+b.Provider+"\x00"+b.Model
	})
	return v, nil
}
func (s *Store) lineageListening(ctx context.Context, segment string, visibleStations map[string]domain.Channel) (LineageListening, error) {
	v := LineageListening{Note: "Recorded audible activity and exact completion occurrences only; no audience is inferred from publication. Historical unmeasured listening is unknown."}
	// Segment-level totals combine accessible stations and standalone listening.
	// Distinct listener identities are aggregate-only and are never returned.
	var sessionsTable int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='table' AND name='listener_segment_time'").Scan(&sessionsTable); err != nil {
		return v, err
	}
	listeners := map[string]bool{}
	completions := 0
	var listened int64
	hasActivity := false
	if sessionsTable > 0 {
		rows, err := s.db.QueryContext(ctx, `SELECT t.listener_id,coalesce(se.station_id,''),t.listened_ms FROM listener_segment_time t JOIN listener_sessions se ON se.listener_id=t.listener_id AND se.session_id=t.session_id WHERE t.segment_id=? AND t.listened_ms>0`, segment)
		if err != nil {
			return v, err
		}
		for rows.Next() {
			var listener, station string
			var ms int64
			if err = rows.Scan(&listener, &station, &ms); err != nil {
				rows.Close()
				return v, err
			}
			if station != "" {
				if _, visible := visibleStations[station]; !visible {
					continue
				}
			}
			listeners[listener] = true
			listened += ms
			hasActivity = true
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return v, err
		}
	}
	rows, err := s.db.QueryContext(ctx, "SELECT listener_id,station_id FROM listener_completion_facts WHERE segment_id=?", segment)
	if err != nil {
		return v, err
	}
	for rows.Next() {
		var listener, station string
		if err = rows.Scan(&listener, &station); err != nil {
			rows.Close()
			return v, err
		}
		if _, visible := visibleStations[station]; !visible {
			continue
		}
		listeners[listener] = true
		completions++
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return v, err
	}
	if err = s.db.QueryRowContext(ctx, `SELECT count(*) FROM listener_history h WHERE h.segment_id=? AND NOT EXISTS(SELECT 1 FROM listener_completion_facts f WHERE f.segment_id=h.segment_id AND f.listener_id=h.listener_id)`, segment).Scan(&v.LegacyCompletions); err != nil {
		return v, err
	}
	if hasActivity || completions > 0 {
		count := len(listeners)
		v.Listeners = &count
		v.Completions = &completions
	}
	if hasActivity {
		v.ListenedMS = &listened
	}
	return v, nil
}
