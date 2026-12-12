package domain

import (
	"fmt"
	"strings"
	"time"
)

const (
	ExplanationFull     = "full"
	ExplanationFollowUp = "follow_up"
	OriginFrame         = "editorial_frame"
)

type FrameReportRevision struct {
	ReportID     string `json:"report_id"`
	Revision     int    `json:"revision"`
	EvidenceHash string `json:"evidence_hash"`
}

type FrameMember struct {
	ReportRevisions  []FrameReportRevision `json:"report_revisions,omitempty"`
	StoryID          string                `json:"story_id"`
	Development      int                   `json:"development"`
	EvidenceRevision int                   `json:"evidence_revision"`
	AcquisitionScope string                `json:"acquisition_scope"`
	ReportIDs        []string              `json:"report_ids"`
	Relationship     string                `json:"relationship"`
}
type StoryFrame struct {
	ID               string        `json:"id"`
	StationID        string        `json:"station_id"`
	AcquisitionScope string        `json:"acquisition_scope"`
	Question         string        `json:"question"`
	Members          []FrameMember `json:"members"`
}

// Validate requires explicit supported relationships; callers cannot establish
// membership from topic/company overlap or transitive similarity.
func (f StoryFrame) Validate() error {
	if f.ID == "" || f.StationID == "" || strings.TrimSpace(f.Question) == "" || len(f.Members) == 0 {
		return fmt.Errorf("frame identity, question and evidence are required")
	}
	seen := map[string]bool{}
	for _, m := range f.Members {
		if m.StoryID == "" || seen[m.StoryID] || m.Development < 1 || m.EvidenceRevision < 1 || m.AcquisitionScope != f.AcquisitionScope || len(m.ReportIDs) == 0 || strings.TrimSpace(m.Relationship) == "" {
			return fmt.Errorf("frame members require distinct same-scope events and supported relationships")
		}
		for _, id := range m.ReportIDs {
			if id == "" {
				return fmt.Errorf("frame member requires exact nonempty report IDs")
			}
		}
		seen[m.StoryID] = true
	}
	return nil
}

type FrameTarget struct {
	ContextTargetIDs  []string    `json:"context_target_ids,omitempty"`
	Coverage          CoverageKey `json:"coverage"`
	DevelopmentID     string      `json:"development_id"`
	Sequence          int         `json:"sequence"`
	Frame             StoryFrame  `json:"frame"`
	PromisedPoints    []string    `json:"promised_points"`
	OrientationPoints []string    `json:"orientation_points"`
	Story             Story       `json:"story"`
	EvidenceHash      string      `json:"evidence_hash"`
	FirstEligibleAt   time.Time   `json:"first_eligible_at"`
	ApprovedAt        time.Time   `json:"approved_at"`
}

func (t FrameTarget) Validate() error {
	if err := t.Frame.Validate(); err != nil {
		return err
	}
	if !t.Coverage.Valid() || t.Coverage.StoryID != t.Frame.ID || t.Coverage.StationID != t.Frame.StationID || t.Sequence < 1 || t.Coverage.Development != t.Sequence || t.DevelopmentID == "" || len(t.PromisedPoints) == 0 || len(t.OrientationPoints) == 0 || t.EvidenceHash == "" || t.ApprovedAt.IsZero() {
		return fmt.Errorf("target requires an approved development and exact evidence")
	}
	for _, points := range [][]string{t.PromisedPoints, t.OrientationPoints} {
		for _, point := range points {
			if strings.TrimSpace(point) == "" {
				return fmt.Errorf("target explanation points must be nonempty")
			}
		}
	}
	return nil
}

type FrameBaseline struct {
	Coverage CoverageKey `json:"coverage"`
	Sequence int         `json:"sequence"`
	// These points are proved from the immutable baseline publication by the
	// server at approval, not asserted by the listener or inferred from history.
	ProvedPoints []string `json:"proved_points"`
}
type FrameExplanation struct {
	Kind            string          `json:"kind"`
	DeliveredPoints []string        `json:"delivered_points"`
	Baselines       []FrameBaseline `json:"allowed_baselines,omitempty"`
}

func pointsContain(have, need []string) bool {
	set := map[string]bool{}
	for _, p := range have {
		if p != "" {
			set[p] = true
		}
	}
	for _, p := range need {
		if p == "" || !set[p] {
			return false
		}
	}
	return true
}
func (v FrameExplanation) Validate(t FrameTarget) error {
	if err := t.Validate(); err != nil {
		return err
	}
	required := append(append([]string{}, t.PromisedPoints...), t.OrientationPoints...)
	switch v.Kind {
	case ExplanationFull:
		if len(v.Baselines) != 0 || !pointsContain(v.DeliveredPoints, required) {
			return fmt.Errorf("full explanation must supply current points and original orientation")
		}
	case ExplanationFollowUp:
		if len(v.Baselines) == 0 {
			return fmt.Errorf("follow-up requires proved baselines")
		}
		for _, b := range v.Baselines {
			if !b.Coverage.Valid() || b.Coverage.StationID != t.Coverage.StationID || b.Coverage.StoryID != t.Coverage.StoryID || b.Sequence < 1 || b.Coverage.Development != b.Sequence || b.Sequence >= t.Sequence || b.Coverage.Development == t.Coverage.Development || b.Coverage.TreatmentEpoch != t.Coverage.TreatmentEpoch || b.Coverage.CorrectionEpoch != t.Coverage.CorrectionEpoch || !pointsContain(append(append([]string{}, v.DeliveredPoints...), b.ProvedPoints...), required) {
				return fmt.Errorf("follow-up baseline does not prove compatible complete coverage")
			}
		}
	default:
		return fmt.Errorf("unknown explanation kind")
	}
	return nil
}

// SelectFrameExplanation accepts only coverage IDs loaded from the server's
// accepted same-listener completion facts. Client outbox, active playback and
// legacy event completions are deliberately not prerequisites.
func SelectFrameExplanation(t FrameTarget, full FrameExplanation, follow *FrameExplanation, accepted map[string]bool) (FrameExplanation, error) {
	if err := full.Validate(t); err != nil || full.Kind != ExplanationFull {
		return FrameExplanation{}, fmt.Errorf("invalid full explanation")
	}
	if follow != nil && follow.Validate(t) == nil && follow.Kind == ExplanationFollowUp {
		for _, b := range follow.Baselines {
			if accepted[b.Coverage.ID()] {
				return *follow, nil
			}
		}
	}
	return full, nil
}

// FramePreparationKey distinguishes shared variants while target coverage is
// stable across evidence revisions, cast changes and publication counts.
func FramePreparationKey(t FrameTarget, v FrameExplanation, settings, cast, providers string) string {
	return Hash("frame-preparation-v1", t.Coverage.ID(), v.Kind, JSONHash(v.Baselines), t.EvidenceHash, JSONHash(t.Frame.Members), JSONHash(v.DeliveredPoints), settings, cast, providers)
}

// FrameVariant pins the reviewed delivery contract to one immutable segment.
// These are production records, not a second completion/history subsystem.
type FrameVariant struct {
	ContextTargetIDs []string         `json:"context_target_ids,omitempty"`
	ID               string           `json:"id"`
	TargetID         string           `json:"target_id"`
	PreparationID    string           `json:"preparation_id"`
	Explanation      FrameExplanation `json:"explanation"`
	SegmentID        string           `json:"segment_id"`
	SettingsVersion  int              `json:"settings_version"`
}

func (t FrameTarget) ID() string {
	return Hash("frame-target-v1", t.Coverage.ID(), t.DevelopmentID, t.EvidenceHash, JSONHash(t.Frame), JSONHash(t.PromisedPoints), JSONHash(t.OrientationPoints), JSONHash(t.ContextTargetIDs))
}
func (t FrameTarget) StationCoverage() StationCoverage {
	return StationCoverage{StationID: t.Coverage.StationID, Coverage: t.Coverage, CoverageID: t.Coverage.ID(), Provenance: CoverageAutomatic, FirstEligibleAt: t.FirstEligibleAt, GlobalDevelopment: t.Sequence}
}

// ApproveFrameDevelopment is independent of variant/publication order.
// Corroboration keeps the existing decision, coverage and reporting clock.
func ApproveFrameDevelopment(prior *FrameTarget, next FrameTarget, material bool, now time.Time) (FrameTarget, error) {
	next.Sequence = 1
	next.FirstEligibleAt = next.Story.LatestPublishedAt
	if next.FirstEligibleAt.IsZero() {
		next.FirstEligibleAt = now.UTC()
	}
	next.ApprovedAt = now.UTC()
	if prior != nil {
		if prior.Frame.ID != next.Frame.ID || prior.Frame.StationID != next.Frame.StationID || prior.Frame.Question != next.Frame.Question || prior.Frame.AcquisitionScope != next.Frame.AcquisitionScope {
			return next, fmt.Errorf("a changed question or scope needs a new frame identity")
		}
		next.Sequence = prior.Sequence
		next.DevelopmentID = prior.DevelopmentID
		next.ApprovedAt = prior.ApprovedAt
		next.FirstEligibleAt = prior.FirstEligibleAt
		next.Coverage = prior.Coverage
		// Original orientation remains stable for a bounded question. Material
		// changes to its meaning require a new frame, not inferred equivalence.
		next.OrientationPoints = append([]string{}, prior.OrientationPoints...)
		if material {
			next.Sequence++
			next.FirstEligibleAt = next.Story.LatestPublishedAt
			next.ApprovedAt = now.UTC()
			next.DevelopmentID = ""
			next.Coverage.TreatmentEpoch = 0
			next.Coverage.CorrectionEpoch = 0
		} else {
			next.PromisedPoints = append([]string{}, prior.PromisedPoints...)
		}
	}
	next.Coverage.StationID = next.Frame.StationID
	next.Coverage.StoryID = next.Frame.ID
	next.Coverage.Development = next.Sequence
	if next.DevelopmentID == "" {
		next.DevelopmentID = Hash("frame-development-v1", next.Frame.StationID, next.Frame.ID, fmt.Sprint(next.Sequence), next.EvidenceHash)
	}
	return next, next.Validate()
}
