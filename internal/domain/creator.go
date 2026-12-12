package domain

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/editorial/limits"
)

const (
	OriginCreator        = "creator"
	OriginReported       = "reported"
	PublicationManual    = "manual"
	PublicationAutomatic = "automatic"
	SourcesOriginalOnly  = "original_only"
	SourcesCatalog       = "catalog"
)

// SharedReporting excludes authored stories from acquisition clustering and
// automatic production, including legacy stations with unrestricted sources.
func SharedReporting(story Story) bool {
	return story.Origin == "" || story.Origin == OriginReported
}

func (channel Channel) ManualPublication() bool { return channel.PublicationMode == PublicationManual }

// HiddenFrom reports whether the station is private to someone other than
// actor. Nobody else reaches it, administrators included: an operator who must
// inspect a private station does so in the database, not through the app.
func (channel Channel) HiddenFrom(actor string) bool {
	return channel.Visibility == "private" && channel.OwnerID != "system" && (actor == "" || channel.OwnerID != actor)
}

type Reference struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	URL   string `json:"url"`
}

// PublicReferenceURL validates reference syntax and a narrow credential-query
// guard. It preserves the supplied URL and never fetches it; validation cannot
// establish public reachability or prove that no secret appears in its text.
func PublicReferenceURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || u.Opaque != "" || len(raw) > 2000 {
		return "", fmt.Errorf("use an absolute HTTP(S) reference without embedded credentials")
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return "", fmt.Errorf("the reference query is malformed")
	}
	for key := range query {
		normalized := strings.NewReplacer("-", "", "_", "").Replace(strings.ToLower(key))
		switch normalized {
		case "accesstoken", "apikey", "authorization", "auth", "bearer", "credential", "password", "secret", "session", "sessionid", "signature", "sig", "token", "xamzsignature", "xamzcredential", "xamzsecuritytoken":
			return "", fmt.Errorf("remove credential-bearing query parameters before sharing a reference")
		}
	}
	return raw, nil
}

type CreatorContent struct {
	// Only the producer can supply this writing decision; clients cannot.
	GeneratedLength *SegmentLength           `json:"-"`
	Title           string                   `json:"title"`
	Context         string                   `json:"context"`
	References      []Reference              `json:"references"`
	StoryReferences []StoryDocumentReference `json:"story_references,omitempty"`
	Turns           []Turn                   `json:"turns"`
}

// NormalizeCreatorContent allows incomplete saved work. Cast, completeness and
// the configured word ceiling are checked at publication, never by a provider.
func NormalizeCreatorContent(value CreatorContent) (CreatorContent, error) {
	value.Title = strings.TrimSpace(value.Title)
	if len([]rune(value.Title)) > 500 || len([]rune(value.Context)) > 12000 || len(value.Turns) > limits.MaxGeneratedScriptTurns || len(value.References) > 16 {
		return value, fmt.Errorf("keep the title within 500 characters, context within 12,000, references within 16 and speaker turns within %d", limits.MaxGeneratedScriptTurns)
	}
	refs := []Reference{}
	seen := map[string]bool{}
	for _, reference := range value.References {
		canonical, err := PublicReferenceURL(reference.URL)
		if err != nil {
			return value, err
		}
		reference.ID, reference.URL = Hash("creator-reference-v1", canonical), canonical
		reference.Title = strings.TrimSpace(reference.Title)
		if reference.Title == "" || len([]rune(reference.Title)) > 500 || seen[reference.ID] {
			return value, fmt.Errorf("give each distinct public reference a title within 500 characters")
		}
		seen[reference.ID] = true
		refs = append(refs, reference)
	}
	value.References = refs
	storyReferences, err := normalizeStoryDocumentReferences(value.StoryReferences)
	if err != nil {
		return value, err
	}
	value.StoryReferences = storyReferences
	turns := append([]Turn{}, value.Turns...)
	for i, turn := range turns {
		if len([]rune(turn.Text)) > 16000 || len(turn.HostID) > 80 || len(turn.SourceIDs) > 32 {
			return value, fmt.Errorf("keep speaker turns and citations within the editor limits")
		}
		turn.SourceIDs = Unique(turn.SourceIDs)
		turns[i] = turn
	}
	value.Turns = turns
	return value, nil
}

type CreatorDraft struct {
	// Ceilings are computed on API reads, never taken from a saved draft.
	WordCeiling             int                          `json:"word_ceiling,omitempty"`
	TurnCeiling             int                          `json:"turn_ceiling,omitempty"`
	Group                   *StoryFrame                  `json:"group,omitempty"`
	ID                      string                       `json:"id"`
	ExternalID              string                       `json:"external_id,omitempty"`
	StationID               string                       `json:"station_id"`
	OwnerID                 string                       `json:"-"`
	Revision                int                          `json:"revision"`
	Origin                  string                       `json:"origin"`
	StoryID                 string                       `json:"story_id"`
	FromSegmentID           string                       `json:"from_segment_id,omitempty"`
	SourceCoverage          *StationCoverage             `json:"source_coverage,omitempty"`
	StorySnapshot           Story                        `json:"story_snapshot"`
	CopiedStoryReferences   []StoryDocumentSnapshot      `json:"copied_story_references,omitempty"`
	CopiedReferenceAudience string                       `json:"copied_reference_audience,omitempty"`
	Evidence                []Article                    `json:"evidence"`
	Content                 CreatorContent               `json:"content"`
	SourceReview            string                       `json:"source_review,omitempty"`
	Review                  string                       `json:"review"`
	Generation              *CreatorGenerationProvenance `json:"generation,omitempty"`
	CreatedAt               time.Time                    `json:"created_at"`
	UpdatedAt               time.Time                    `json:"updated_at"`
}

// CoverageKey identifies what was heard within one station, independent of the
// exact immutable publication and audio identity retained in completion facts.
// CorrectionEpoch is reserved for explicitly reviewed material corrections;
// owner declarations alone never advance it.
type CoverageKey struct {
	StationID       string `json:"station_id"`
	StoryID         string `json:"story_id"`
	Development     int    `json:"development"`
	TreatmentEpoch  int    `json:"treatment_epoch"`
	CorrectionEpoch int    `json:"correction_epoch"`
}

type Publication struct {
	Group                 *StoryFrame             `json:"group,omitempty"`
	ID                    string                  `json:"id"`
	StationID             string                  `json:"station_id"`
	SegmentID             string                  `json:"segment_id"`
	StoryID               string                  `json:"story_id"`
	DraftID               string                  `json:"draft_id"`
	ScriptRevision        int                     `json:"script_revision"`
	SettingsVersion       int                     `json:"settings_version"`
	PredecessorID         string                  `json:"predecessor_id,omitempty"`
	Origin                string                  `json:"origin"`
	AuthorKind            string                  `json:"author_kind"`
	AuthorHandle          string                  `json:"author_handle"`
	Audience              string                  `json:"audience"`
	Review                string                  `json:"review"`
	SourceReview          string                  `json:"source_review,omitempty"`
	ChangeKind            string                  `json:"change_kind"`
	Development           int                     `json:"development"`
	CoverageDevelopment   int                     `json:"coverage_development,omitempty"`
	TreatmentEpoch        int                     `json:"treatment_epoch"`
	CorrectionEpoch       int                     `json:"correction_epoch"`
	CorrectionReview      string                  `json:"correction_review,omitempty"`
	CorrectionRequestedAt time.Time               `json:"correction_requested_at,omitzero"`
	CorrectionReviewedAt  time.Time               `json:"correction_reviewed_at,omitzero"`
	FirstEligibleAt       time.Time               `json:"first_eligible_at"`
	PublishedAt           time.Time               `json:"published_at"`
	StorySnapshot         Story                   `json:"story"`
	StoryReferences       []StoryDocumentSnapshot `json:"story_references,omitempty"`
	Hosts                 []Host                  `json:"hosts"`
	SupersededAt          time.Time               `json:"superseded_at,omitzero"`
	WithdrawnAt           time.Time               `json:"withdrawn_at,omitzero"`
}

func (value Publication) Coverage() CoverageKey {
	development := value.CoverageDevelopment
	if development == 0 {
		development = value.Development
	}
	return CoverageKey{value.StationID, value.StoryID, development, value.TreatmentEpoch, value.CorrectionEpoch}
}

// PlanCreatorPublication preserves reporting and correction lineage. Distinct
// treatments advance authored coverage; declaring a correction only requests
// review and cannot manufacture a factual development or freshness.
func PlanCreatorPublication(current *Publication, next Publication, change string, now time.Time) (Publication, error) {
	if change != "style" && change != "treatment" && change != "correction" {
		return next, fmt.Errorf("choose style, treatment or correction")
	}
	next.ChangeKind, next.PublishedAt = change, now.UTC()
	if current == nil {
		if change == "correction" {
			return next, fmt.Errorf("a correction needs a previous publication")
		}
		next.ChangeKind = "initial"
		return next, nil
	}
	if current.StationID != next.StationID || current.StoryID != next.StoryID || next.Development < current.Development {
		return next, fmt.Errorf("the draft's reporting development is older than the current publication")
	}
	// A mapped station lineage remains local even when the exact factual
	// snapshot uses a larger global development. An explicit source mapping
	// takes precedence; older publications keep their legacy JSON fallback.
	if next.CoverageDevelopment == 0 && current.CoverageDevelopment > 0 {
		next.CoverageDevelopment = current.CoverageDevelopment
		if next.Development > current.Development {
			next.CoverageDevelopment++
		}
	}
	if next.Coverage().Development < current.Coverage().Development {
		return next, fmt.Errorf("the draft's station coverage is older than the current publication")
	}
	next.PredecessorID = current.ID
	if next.Coverage().Development > current.Coverage().Development {
		next.ChangeKind, next.TreatmentEpoch, next.CorrectionEpoch = "development", 0, 0
		return next, nil
	}
	next.FirstEligibleAt = current.FirstEligibleAt
	next.TreatmentEpoch, next.CorrectionEpoch = current.TreatmentEpoch, current.CorrectionEpoch
	next.CorrectionReview = current.CorrectionReview
	next.CorrectionRequestedAt, next.CorrectionReviewedAt = current.CorrectionRequestedAt, current.CorrectionReviewedAt
	if change == "treatment" {
		next.TreatmentEpoch++
	}
	if change == "correction" {
		next.CorrectionReview, next.CorrectionRequestedAt = "pending", now.UTC()
	}
	return next, nil
}

// PublicationEligible is the single current-publication admission rule used by
// creator preview and production. Audience authorization is checked separately
// on every read, including historical/cached recordings.
func PublicationEligible(channel Channel, value Publication, now time.Time) bool {
	if !channel.ManualPublication() || value.StationID != channel.ID || !value.SupersededAt.IsZero() || !value.WithdrawnAt.IsZero() || value.FirstEligibleAt.IsZero() || value.FirstEligibleAt.After(now) {
		return false
	}
	if channel.SourceMode == SourcesOriginalOnly && value.Origin != OriginCreator {
		return false
	}
	return now.Sub(value.FirstEligibleAt) <= time.Duration(channel.CurationSettings().MaxAgeHours)*time.Hour
}

// CanReadPublication combines the pinned publication audience with the live
// station policy. Sharing a station later does not publish its private drafts
// or a publication that was explicitly made for its owner only.
func CanReadPublication(channel Channel, value Publication, actor string, admin bool) bool {
	if channel.ID != value.StationID || channel.HiddenFrom(actor) {
		return false
	}
	if admin || actor != "" && actor == channel.OwnerID {
		return true
	}
	return value.WithdrawnAt.IsZero() && (value.Audience == "community" || value.Audience == "public") && (channel.Visibility == "community" || channel.Visibility == "public")
}
