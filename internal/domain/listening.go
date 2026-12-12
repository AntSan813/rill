package domain

import "time"

const (
	CoverageAutomatic = "station_lineage_v1"
	CoverageCreator   = "creator_publication"
	CoverageLegacy    = "legacy_segment_snapshot"
)

// StationCoverage pins listener coverage to an exact immutable station/segment
// association. GlobalDevelopment is provenance, never a listener ordering key.
// Automatic Development is a station-local lineage counter; creator coverage
// remains the explicit publication key.
type StationCoverage struct {
	StationID         string      `json:"station_id"`
	SegmentID         string      `json:"segment_id"`
	PublicationID     string      `json:"publication_id"`
	Coverage          CoverageKey `json:"coverage"`
	CoverageID        string      `json:"coverage_id"`
	Provenance        string      `json:"provenance"`
	FirstEligibleAt   time.Time   `json:"first_eligible_at"`
	AssociatedAt      time.Time   `json:"associated_at"`
	GlobalDevelopment int         `json:"global_development"`
}

func (key CoverageKey) Valid() bool {
	return key.StationID != "" && key.StoryID != "" && key.Development > 0 && key.TreatmentEpoch >= 0 && key.CorrectionEpoch >= 0
}

func (key CoverageKey) ID() string { return Hash("station-coverage-v1", JSONHash(key)) }

// AutomaticCoverage is shared by selection and publication. A recap (including
// a cast/context rewrite) preserves coverage and age. Only an actual scoped
// update advances the station-local development. Evidence hashes do not decide
// whether a development occurred.
func AutomaticCoverage(station, story, mode string, prior *StationCoverage, firstEligibleAt time.Time) StationCoverage {
	value := StationCoverage{StationID: station, Coverage: CoverageKey{StationID: station, StoryID: story, Development: 1}, Provenance: CoverageAutomatic, FirstEligibleAt: firstEligibleAt.UTC()}
	if prior != nil && prior.Coverage.Valid() && prior.Coverage.StationID == station && prior.Coverage.StoryID == story {
		value.Coverage = prior.Coverage
		value.FirstEligibleAt = prior.FirstEligibleAt
		if mode == "update" {
			value.Coverage.Development++
			value.Coverage.TreatmentEpoch, value.Coverage.CorrectionEpoch = 0, 0
			value.FirstEligibleAt = firstEligibleAt.UTC()
		}
	}
	value.CoverageID = value.Coverage.ID()
	return value
}

func AutomaticPublicationID(station, segment string) string {
	return Hash("station-publication-v1", station, segment)
}

func CreatorCoverage(value Publication) StationCoverage {
	key := value.Coverage()
	return StationCoverage{StationID: value.StationID, SegmentID: value.SegmentID, PublicationID: value.ID, Coverage: key, CoverageID: key.ID(), Provenance: CoverageCreator, FirstEligibleAt: value.FirstEligibleAt, AssociatedAt: value.PublishedAt, GlobalDevelopment: value.Development}
}

// ExactCompletion is an immutable accepted occurrence. AuthenticatedAccountID
// and TestTraffic are populated by the server, never trusted request fields.
// Coverage is returned from the published association; a client echo is only
// an assertion that it completed that exact publication.
type ExactCompletion struct {
	CompletionID           string      `json:"completion_id"`
	StationID              string      `json:"station_id"`
	PublicationID          string      `json:"publication_id"`
	SegmentID              string      `json:"segment_id"`
	Coverage               CoverageKey `json:"coverage"`
	CoverageID             string      `json:"coverage_id"`
	CoverageProvenance     string      `json:"coverage_provenance"`
	CompletedAt            time.Time   `json:"completed_at"`
	AuthenticatedAccountID string      `json:"-"`
	TestTraffic            bool        `json:"-"`
}
