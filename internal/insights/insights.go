// Package insights defines metric metadata and snapshots of authorized SQL results.
// It contains no storage, provider calls, or listener identity in response types.
package insights

import (
	"errors"
	"time"
)

var ErrQuery = errors.New("invalid insight query")

type Query struct {
	From, To               time.Time
	Actor, Station, Cohort string
	// IncludeHidden is reserved for leader-owned rollup production, never an API parameter.
	IncludeHidden bool
}

func (q Query) Valid() bool {
	return !q.From.IsZero() && !q.To.IsZero() && q.To.After(q.From) && q.To.Sub(q.From) <= InsightWindowMaxDays*24*time.Hour && (q.Cohort == "real" || q.Cohort == "all" || q.Cohort == "guests")
}

// Metric is a definition value. Source and Measure select a shared store SQL
// calculation, which owns the counting and distinct-selection rules.
type Metric struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Definition       string   `json:"definition"`
	Unit             string   `json:"unit"`
	Counts           string   `json:"counts"`
	Breakdowns       []string `json:"breakdowns"`
	DayBasis         string   `json:"day_basis"`
	Records          string   `json:"records"`
	Series           string   `json:"series"`
	SeriesReason     string   `json:"series_reason"`
	Cohorted         bool     `json:"cohorted"`
	BreakdownOnly    bool     `json:"breakdown_only,omitempty"`
	SmallSampleBelow int      `json:"small_sample_below"`
	Source           string   `json:"-"`
	// Measure selects an existing source calculation independently of the metric ID.
	Measure string `json:"-"`
	// DailyAdditive permits summing SQL day contributions within a live read.
	DailyAdditive       bool   `json:"-"`
	Ratio               bool   `json:"-"`
	Percentile          bool   `json:"-"`
	NoDenominator       string `json:"-"`
	MissingAmountReason string `json:"-"`
}

func (m Metric) Allows(by string) bool {
	for _, allowed := range m.Breakdowns {
		if by == allowed {
			return true
		}
	}
	return false
}

// Contribution contains aggregate SQL totals, including saved rollup totals.
type Contribution struct {
	Numerator, Denominator, Unknown float64
	Count                           int64
}

// Snapshot retains both sides of a ratio and missing amounts explicitly.
type Snapshot struct {
	Value       *float64 `json:"value"`
	Numerator   float64  `json:"numerator"`
	Denominator float64  `json:"denominator"`
	Unknown     float64  `json:"unknown"`
	Count       int64    `json:"count"`
	SmallSample bool     `json:"small_sample"`
	Median      *float64 `json:"median,omitempty"`
	P90         *float64 `json:"p90,omitempty"`
	Reason      string   `json:"reason,omitempty"`
}

type MetricResult struct {
	ID string `json:"id"`
	Snapshot
	Previous *Snapshot `json:"previous,omitempty"`
	Series   []Point   `json:"series"`
	DayBasis string    `json:"day_basis"`
	TimeZone string    `json:"time_zone"`
}
type Point struct {
	Day string `json:"day"`
	Snapshot
}
type BreakdownRow struct {
	Key         string  `json:"key"`
	Label       string  `json:"label"`
	Numerator   float64 `json:"numerator"`
	Denominator float64 `json:"denominator"`
	Unknown     float64 `json:"unknown"`
	Count       int64   `json:"count"`
}

// Record is an allowlist, never a workflow, report, or account serialization.
// ID must be privacy-safe (hashed for facts whose source key includes identity).
type Record struct {
	ID               string     `json:"id"`
	Kind             string     `json:"kind"`
	At               time.Time  `json:"at"`
	StoryID          string     `json:"story_id,omitempty"`
	SegmentID        string     `json:"segment_id,omitempty"`
	PublicationID    string     `json:"publication_id,omitempty"`
	OperationID      string     `json:"operation_id,omitempty"`
	FetchID          int64      `json:"fetch_id,omitempty"`
	ReportID         string     `json:"report_id,omitempty"`
	SourceID         string     `json:"source_id,omitempty"`
	StationID        string     `json:"station_id,omitempty"`
	Title            string     `json:"title,omitempty"`
	Publisher        string     `json:"publisher,omitempty"`
	ListenerLabel    string     `json:"listener_label,omitempty"`
	Outcome          string     `json:"outcome,omitempty"`
	Code             string     `json:"code,omitempty"`
	Provider         string     `json:"provider,omitempty"`
	Model            string     `json:"model,omitempty"`
	Stage            string     `json:"stage,omitempty"`
	Format           string     `json:"format,omitempty"`
	Status           string     `json:"status,omitempty"`
	Category         string     `json:"category,omitempty"`
	Rating           string     `json:"rating,omitempty"`
	Reasons          []string   `json:"reasons,omitempty"`
	Fit              *bool      `json:"fit,omitempty"`
	Weight           string     `json:"weight,omitempty"`
	Matched          *bool      `json:"matched,omitempty"`
	Published        *bool      `json:"published,omitempty"`
	Recorded         *bool      `json:"recorded,omitempty"`
	Terminal         *bool      `json:"terminal,omitempty"`
	Value            *float64   `json:"value,omitempty"`
	Numerator        float64    `json:"numerator"`
	Denominator      float64    `json:"denominator"`
	Unknown          float64    `json:"unknown"`
	ListenedMS       int64      `json:"listened_ms,omitempty"`
	WaitMS           int64      `json:"wait_ms,omitempty"`
	PositionMS       int64      `json:"position_ms,omitempty"`
	DurationMS       int64      `json:"duration_ms,omitempty"`
	PlayID           string     `json:"play_id,omitempty"`
	Guest            bool       `json:"guest,omitempty"`
	Cohort           string     `json:"cohort,omitempty"`
	Client           string     `json:"client,omitempty"`
	Control          string     `json:"control,omitempty"`
	PlayerStyle      string     `json:"player_style,omitempty"`
	LighterVisuals   bool       `json:"lighter_visuals,omitempty"`
	Timezone         string     `json:"timezone,omitempty"`
	TimezoneInferred bool       `json:"timezone_inferred,omitempty"`
	LocalHour        *int       `json:"local_hour,omitempty"`
	FirstAudioMS     *int64     `json:"first_audio_ms,omitempty"`
	EndedAt          *time.Time `json:"ended_at,omitempty"`
	EndReason        string     `json:"end_reason,omitempty"`
	AudibleMS        int64      `json:"audible_ms,omitempty"`
	CoveredMask      int64      `json:"covered_mask,omitempty"`
	Timeline         []bool     `json:"timeline,omitempty"`
	Fingerprint      string     `json:"fingerprint,omitempty"`
	Name             string     `json:"name,omitempty"`
	Frame            string     `json:"frame,omitempty"`
	Build            string     `json:"build,omitempty"`
	Route            string     `json:"route,omitempty"`
	RetrievedAt      *time.Time `json:"retrieved_at,omitempty"`
	PublishedAt      *time.Time `json:"published_at,omitempty"`
	FirstPlayAt      *time.Time `json:"first_play_at,omitempty"`
}
type RecordsPage struct {
	Kind       string   `json:"kind"`
	Records    []Record `json:"records"`
	NextCursor string   `json:"next_cursor,omitempty"`
}

// Finish derives display values from SQL totals without selecting or counting rows.
func Finish(m Metric, c Contribution) Snapshot {
	if m.BreakdownOnly {
		return Snapshot{Reason: "breakdown_only"}
	}
	v := Snapshot{Numerator: c.Numerator, Denominator: c.Denominator, Unknown: c.Unknown, Count: c.Count}
	if m.Percentile {
		v.SmallSample = c.Count < SmallSampleBelow
		if v.SmallSample {
			v.Reason = "small_sample"
			return v
		}
		// Percentiles come from SQL ranks; totals alone cannot supply them.
		v.Reason = "percentiles_require_records"
		return v
	}
	if m.Ratio {
		v.SmallSample = c.Denominator < SmallSampleBelow
		if c.Denominator <= 0 {
			v.Reason = m.NoDenominator
			if v.Reason == "" {
				v.Reason = "no_denominator"
			}
			return v
		}
		if m.MissingAmountReason != "" && c.Count > 0 && float64(c.Count) == c.Unknown {
			v.Reason = m.MissingAmountReason
			return v
		}
		n := c.Numerator / c.Denominator
		v.Value = &n
		return v
	}
	v.SmallSample = c.Count < SmallSampleBelow
	if m.MissingAmountReason != "" && c.Count > 0 && float64(c.Count) == c.Unknown {
		v.Reason = m.MissingAmountReason
		return v
	}
	n := c.Numerator
	v.Value = &n
	return v
}
