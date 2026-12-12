// Package analytics aggregates accepted provenance without calling providers
// or inferring accounts, publications or prices from present-day settings.
package analytics

import (
	"errors"
	"sort"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

var ErrPeriod = errors.New("analytics period must be 7, 30 or 90 days")

type Window struct {
	Days     int       `json:"days"`
	From     time.Time `json:"from"`
	To       time.Time `json:"to"`
	AsOf     time.Time `json:"as_of"`
	TimeZone string    `json:"time_zone"`
}

func NewWindow(days int, now time.Time) (Window, error) {
	if days != 7 && days != 30 && days != 90 {
		return Window{}, ErrPeriod
	}
	now = now.UTC()
	from := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, 1-days)
	return Window{Days: days, From: from, To: now, AsOf: now, TimeZone: "UTC"}, nil
}

func (w Window) Contains(at time.Time) bool { return !at.Before(w.From) && !at.After(w.To) }
func (w Window) ContainsDay(day string) bool {
	return day >= w.From.Format(time.DateOnly) && day <= w.To.Format(time.DateOnly)
}

const ReturningDefinition = "Authenticated accounts with positive audible time on at least two distinct UTC dates in this period."

// Activity is internal input. Listener/account identities never occur in an
// aggregate response. The traffic flag is the one pinned on session creation.
type Activity struct {
	ListenerID, AccountID, StationID, SegmentID, Day, OwnerID string
	ListenedMS                                                int64
	TestTraffic                                               bool
}

type AudienceTotals struct {
	Listeners          int     `json:"listeners"`
	ReturningListeners int     `json:"returning_listeners"`
	ListenedMS         int64   `json:"listened_ms"`
	ListeningMinutes   float64 `json:"listening_minutes"`
}

type Daily struct {
	Day string `json:"day"`
	AudienceTotals
}

type Audience struct {
	Real                AudienceTotals `json:"real"`
	SyntheticQA         AudienceTotals `json:"synthetic_qa"`
	OwnerSelf           AudienceTotals `json:"owner_self"`
	UnknownListenedMS   int64          `json:"unknown_listened_ms"`
	TotalMeasuredMS     int64          `json:"total_measured_ms"`
	AttributionComplete bool           `json:"attribution_complete"`
	Daily               []Daily        `json:"daily"`
}

// Cohort classifies pinned account/session attribution consistently across
// audience analytics and the metric catalog. Empty account provenance stays unknown.
func Cohort(account string, test bool, listener, owner string) string {
	if account != "" && test {
		return "synthetic_qa"
	}
	if owner != "" && owner != "system" && listener == owner {
		return "owner_self"
	}
	if account == "" {
		return "unknown"
	}
	return "real"
}

// CohortSQL returns the portable SQLite expression equivalent to Cohort.
// Arguments are trusted SQL expressions, not values; bind values separately.
// Nullable account provenance is treated as empty, as in the audience inputs.
func CohortSQL(account, test, listener, owner string) string {
	account = "COALESCE((" + account + "),'')"
	return "(CASE WHEN " + account + "<>'' AND (" + test + ") THEN 'synthetic_qa' " +
		"WHEN (" + owner + ") NOT IN ('','system') AND (" + listener + ")=(" + owner + ") THEN 'owner_self' " +
		"WHEN " + account + "='' THEN 'unknown' ELSE 'real' END)"
}

type audienceBuilder struct {
	ms   int64
	days map[string]map[string]bool
}

func (b *audienceBuilder) add(account, day string, ms int64) {
	b.ms += ms
	if account == "" {
		return
	}
	if b.days == nil {
		b.days = map[string]map[string]bool{}
	}
	if b.days[account] == nil {
		b.days[account] = map[string]bool{}
	}
	b.days[account][day] = true
}
func (b audienceBuilder) totals() AudienceTotals {
	value := AudienceTotals{Listeners: len(b.days), ListenedMS: b.ms, ListeningMinutes: float64(b.ms) / 60000}
	for _, dates := range b.days {
		if len(dates) >= 2 {
			value.ReturningListeners++
		}
	}
	return value
}

func AggregateAudience(w Window, rows []Activity) Audience {
	value := Audience{AttributionComplete: true, Daily: []Daily{}}
	builders := map[string]*audienceBuilder{"real": {}, "synthetic_qa": {}, "owner_self": {}}
	daily := map[string]*audienceBuilder{}
	for _, row := range rows {
		if row.ListenedMS <= 0 || !w.ContainsDay(row.Day) {
			continue
		}
		value.TotalMeasuredMS += row.ListenedMS
		kind := Cohort(row.AccountID, row.TestTraffic, row.ListenerID, row.OwnerID)
		if kind == "unknown" {
			value.UnknownListenedMS += row.ListenedMS
			value.AttributionComplete = false
			continue
		}
		builders[kind].add(row.AccountID, row.Day, row.ListenedMS)
		if kind == "real" {
			if daily[row.Day] == nil {
				daily[row.Day] = &audienceBuilder{}
			}
			daily[row.Day].add(row.AccountID, row.Day, row.ListenedMS)
		}
	}
	value.Real, value.SyntheticQA, value.OwnerSelf = builders["real"].totals(), builders["synthetic_qa"].totals(), builders["owner_self"].totals()
	for at := w.From; !at.After(w.To); at = at.AddDate(0, 0, 1) {
		day := at.Format(time.DateOnly)
		entry := Daily{Day: day}
		if builder := daily[day]; builder != nil {
			entry.AudienceTotals = builder.totals()
		}
		value.Daily = append(value.Daily, entry)
	}
	return value
}

// Publication contains the immutable association and an optional immutable
// title for authorized owner views. It contains no scripts, voices or evidence.
type Publication struct {
	StationID, PublicationID, SegmentID, Title string
	Coverage                                   domain.CoverageKey
	PublishedAt                                time.Time
	Verified                                   bool
}

type Completion struct {
	ListenerID, AccountID, StationID, PublicationID, OwnerID string
	CompletedAt                                              time.Time
	TestTraffic                                              bool
}

type Feedback struct {
	StationID, PublicationID, SegmentID, Category, Status string
	CreatedAt                                             time.Time
}

type FeedbackTotals struct {
	Reports    int            `json:"reports"`
	Open       int            `json:"open"`
	Resolved   int            `json:"resolved"`
	Categories map[string]int `json:"categories"`
	Scope      string         `json:"scope"`
}

func AggregateFeedback(w Window, rows []Feedback) FeedbackTotals {
	value := FeedbackTotals{Categories: map[string]int{"content": 0, "audio": 0, "playback": 0, "other": 0}, Scope: "all_reporters; historical_feedback_cohort_unknown"}
	for _, row := range rows {
		if !w.Contains(row.CreatedAt) {
			continue
		}
		value.Reports++
		if row.Status == "open" {
			value.Open++
		} else if row.Status == "resolved" {
			value.Resolved++
		}
		if _, supported := value.Categories[row.Category]; supported {
			value.Categories[row.Category]++
		}
	}
	return value
}

type Performance struct {
	Title                string    `json:"title,omitempty"`
	PublicationID        string    `json:"publication_id,omitempty"`
	SegmentID            string    `json:"segment_id,omitempty"`
	CoverageID           string    `json:"coverage_id"`
	StoryID              string    `json:"story_id"`
	Development          int       `json:"development"`
	TreatmentEpoch       int       `json:"treatment_epoch"`
	CorrectionEpoch      int       `json:"correction_epoch"`
	PublishedAt          time.Time `json:"published_at"`
	Listeners            int       `json:"listeners"`
	ListenedMS           int64     `json:"listened_ms"`
	ListeningMinutes     float64   `json:"listening_minutes"`
	CompletedOccurrences int       `json:"completed_occurrences"`
	FeedbackReports      int       `json:"feedback_reports"`
}

type PublicationMetrics struct {
	PublishedTreatments *int          `json:"published_treatments"`
	LineageComplete     bool          `json:"publication_lineage_complete"`
	Coverage            []Performance `json:"coverage"`
	Publications        []Performance `json:"publications"`
	CoverageTotal       int           `json:"coverage_total"`
	PublicationsTotal   int           `json:"publications_total"`
	PerformanceLimit    int           `json:"performance_limit"`
	UnmappedListenedMS  int64         `json:"unmapped_listened_ms"`
}

type performanceBuilder struct {
	value    Performance
	audience map[string]bool
}

func (b *performanceBuilder) addActivity(row Activity) {
	b.audience[row.AccountID] = true
	b.value.ListenedMS += row.ListenedMS
}
func (b *performanceBuilder) finish() Performance {
	b.value.Listeners = len(b.audience)
	b.value.ListeningMinutes = float64(b.value.ListenedMS) / 60000
	return b.value
}

func AggregatePublications(w Window, publications []Publication, unknownLineage bool, activity []Activity, completions []Completion, feedback []Feedback, limit int) PublicationMetrics {
	value := PublicationMetrics{Coverage: []Performance{}, Publications: []Performance{}, PerformanceLimit: limit}
	introductions := []domain.TreatmentIntroduction{}
	byPublication, bySegment, byCoverage := map[string]*performanceBuilder{}, map[string]*performanceBuilder{}, map[string]*performanceBuilder{}
	for _, pub := range publications {
		intro := domain.TreatmentIntroduction{Coverage: pub.Coverage, PublishedAt: pub.PublishedAt, Verified: pub.Verified}
		introductions = append(introductions, intro)
		if !pub.Verified || !pub.Coverage.Valid() || pub.PublishedAt.After(w.To) {
			continue
		}
		key := pub.Coverage.ID()
		base := Performance{Title: pub.Title, CoverageID: key, StoryID: pub.Coverage.StoryID, Development: pub.Coverage.Development, TreatmentEpoch: pub.Coverage.TreatmentEpoch, CorrectionEpoch: pub.Coverage.CorrectionEpoch, PublishedAt: pub.PublishedAt}
		if byCoverage[key] == nil {
			byCoverage[key] = &performanceBuilder{value: base, audience: map[string]bool{}}
		} else if pub.PublishedAt.Before(byCoverage[key].value.PublishedAt) {
			byCoverage[key].value.PublishedAt = pub.PublishedAt
			byCoverage[key].value.Title = pub.Title
		}
		base.PublicationID, base.SegmentID = pub.PublicationID, pub.SegmentID
		builder := &performanceBuilder{value: base, audience: map[string]bool{}}
		byPublication[pub.StationID+"\x00"+pub.PublicationID], bySegment[pub.StationID+"\x00"+pub.SegmentID] = builder, builder
	}
	if unknownLineage {
		introductions = append(introductions, domain.TreatmentIntroduction{Verified: false})
	}
	count, complete := domain.IntroducedTreatments(introductions, w.From, w.To)
	value.LineageComplete = complete
	if complete {
		value.PublishedTreatments = &count
	}
	for _, row := range activity {
		if row.ListenedMS <= 0 || !w.ContainsDay(row.Day) || Cohort(row.AccountID, row.TestTraffic, row.ListenerID, row.OwnerID) != "real" {
			continue
		}
		builder := bySegment[row.StationID+"\x00"+row.SegmentID]
		if builder == nil {
			value.UnmappedListenedMS += row.ListenedMS
			continue
		}
		builder.addActivity(row)
		byCoverage[builder.value.CoverageID].addActivity(row)
	}
	for _, row := range completions {
		if !w.Contains(row.CompletedAt) || Cohort(row.AccountID, row.TestTraffic, row.ListenerID, row.OwnerID) != "real" {
			continue
		}
		if builder := byPublication[row.StationID+"\x00"+row.PublicationID]; builder != nil {
			builder.value.CompletedOccurrences++
			byCoverage[builder.value.CoverageID].value.CompletedOccurrences++
		}
	}
	for _, row := range feedback {
		if !w.Contains(row.CreatedAt) {
			continue
		}
		builder := byPublication[row.StationID+"\x00"+row.PublicationID]
		if builder == nil && row.PublicationID == "" {
			builder = bySegment[row.StationID+"\x00"+row.SegmentID]
		}
		if builder != nil {
			builder.value.FeedbackReports++
			byCoverage[builder.value.CoverageID].value.FeedbackReports++
		}
	}
	collect := func(builders map[string]*performanceBuilder) []Performance {
		rows := []Performance{}
		for _, builder := range builders {
			row := builder.finish()
			if w.Contains(row.PublishedAt) || row.ListenedMS > 0 || row.CompletedOccurrences > 0 || row.FeedbackReports > 0 {
				rows = append(rows, row)
			}
		}
		sort.Slice(rows, func(i, j int) bool {
			a, b := rows[i], rows[j]
			if a.ListenedMS != b.ListenedMS {
				return a.ListenedMS > b.ListenedMS
			}
			if a.CompletedOccurrences != b.CompletedOccurrences {
				return a.CompletedOccurrences > b.CompletedOccurrences
			}
			if !a.PublishedAt.Equal(b.PublishedAt) {
				return a.PublishedAt.After(b.PublishedAt)
			}
			return a.CoverageID+a.PublicationID < b.CoverageID+b.PublicationID
		})
		return rows
	}
	value.Coverage, value.Publications = collect(byCoverage), collect(byPublication)
	value.CoverageTotal, value.PublicationsTotal = len(value.Coverage), len(value.Publications)
	if limit > 0 && len(value.Coverage) > limit {
		value.Coverage = value.Coverage[:limit]
	}
	if limit > 0 && len(value.Publications) > limit {
		value.Publications = value.Publications[:limit]
	}
	return value
}
