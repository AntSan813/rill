package domain

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	ProducerBriefVersion = 1

	// PersonaNoteMaxRunes keeps the owner's persona note to one sentence.
	PersonaNoteMaxRunes = 200
	// AudienceWhoMaxRunes leaves room for a short description of listeners.
	AudienceWhoMaxRunes = 160
	// AudienceWantsMax permits all three supported audience goals.
	AudienceWantsMax = 3
	// MissionMaxRunes keeps the mission to one or two sentences.
	MissionMaxRunes = 300
	// SubjectMaxRunes keeps each editorial subject short enough to scan.
	SubjectMaxRunes = 60
	// SubjectsMax keeps each subject list focused and meaningful.
	SubjectsMax = 12
	// StylePhraseMaxRunes keeps each style direction to one short phrase.
	StylePhraseMaxRunes = 80
	// StylePhrasesMax keeps each style list concise.
	StylePhrasesMax = 8
	// StyleNotesMaxRunes preserves the existing writing-instructions allowance.
	StyleNotesMaxRunes = 1000
	// FormatNoteMaxRunes permits one short hint for each presentation format.
	FormatNoteMaxRunes = 160
	// BriefRevisionsListed bounds revision reads without pruning saved revisions.
	BriefRevisionsListed = 20
)

// These IDs are shared data for brief validation and future editorial consumers.
// Adding policy and politics here does not change the current judge contract.
var (
	StoryKinds      = []string{"news", "policy", "politics", "launch", "research", "funding", "customer_story", "tips", "event_promotion", "event_coverage", "opinion", "other"}
	Archetypes      = []string{"wire_editor", "explainer", "analyst", "enthusiast_guide"}
	KnowledgeLevels = []string{"newcomer", "informed", "expert"}
	AudienceWants   = []string{"stay_current", "understand_why", "decide"}
	Treatments      = []string{"skip", "mention", "segment", "deep"}
)

var kindTreatments = map[string]string{
	"news":            "segment",
	"policy":          "segment",
	"politics":        "segment",
	"launch":          "segment",
	"research":        "segment",
	"funding":         "segment",
	"customer_story":  "mention",
	"tips":            "mention",
	"event_coverage":  "mention",
	"opinion":         "mention",
	"other":           "mention",
	"event_promotion": "skip",
}

// KindTreatment applies explicit owner airtime choices to stable kind labels.
// Unrecognized kinds use the conservative "other" treatment.
func KindTreatment(brief ProducerBrief, kind string) string {
	if treatment := brief.Airtime[kind]; treatment != "" && treatment != "producer" {
		return treatment
	}
	if treatment, ok := kindTreatments[kind]; ok {
		return treatment
	}
	return kindTreatments["other"]
}

// TreatmentPoints returns station ranking points, independent of judge weight.
func TreatmentPoints(treatment string) float64 {
	return treatmentPoints[treatment]
}

// Brief format IDs include the planned quick_take format as catalog data only.
// Existing presentation validation and editorial behavior remain independent.
var briefFormatIDs = []string{"quick_take", "two_host", "solo_reporter", "host_critique"}
var briefUpdateIDs = []string{"lead_with_change", "retell"}

type ProducerBrief struct {
	Version       int               `json:"version"`
	Persona       BriefPersona      `json:"persona"`
	Audience      BriefAudience     `json:"audience"`
	Mission       BriefMission      `json:"mission"`
	Airtime       map[string]string `json:"airtime,omitempty"`
	FormatNotes   map[string]string `json:"format_notes,omitempty"`
	Updates       string            `json:"updates"`
	Sourcing      BriefSourcing     `json:"sourcing"`
	Style         BriefStyle        `json:"style"`
	Grandfathered bool              `json:"grandfathered,omitempty"`
}

type BriefPersona struct {
	Archetype string `json:"archetype"`
	Note      string `json:"note,omitempty"`
}

type BriefAudience struct {
	Who       string   `json:"who,omitempty"`
	Knowledge string   `json:"knowledge"`
	Wants     []string `json:"wants"`
}

type BriefMission struct {
	Statement   string   `json:"statement"`
	AlwaysCover []string `json:"always_cover"`
	LeaveOut    []string `json:"leave_out"`
}

type BriefSourcing struct {
	SingleSource bool `json:"single_source"`
	LabelOpinion bool `json:"label_opinion"`
	Responses    bool `json:"responses"`
}

type BriefStyle struct {
	Do    []string `json:"do"`
	Avoid []string `json:"avoid"`
	Notes string   `json:"notes,omitempty"`
}

type ProducerBriefStatus struct {
	Derived bool                   `json:"derived"`
	Missing []string               `json:"missing"`
	OnAir   bool                   `json:"on_air"`
	Invalid []BriefValidationError `json:"invalid,omitempty"`
}

// DefaultProducerBrief supplies optional policy without completing the owner's
// required persona, audience, or mission. Each call owns its collections.
func DefaultProducerBrief() ProducerBrief {
	return ProducerBrief{
		Version:  ProducerBriefVersion,
		Audience: BriefAudience{Wants: []string{}},
		Mission:  BriefMission{AlwaysCover: []string{}, LeaveOut: []string{}},
		Airtime:  map[string]string{"event_promotion": "skip"},
		Updates:  "lead_with_change",
		Sourcing: BriefSourcing{SingleSource: true, LabelOpinion: true, Responses: true},
		Style:    BriefStyle{Do: []string{}, Avoid: []string{}},
	}
}

// EffectiveProducerBrief derives legacy settings only when the station has no
// saved brief revision. Reading never writes or truncates legacy guidance.
func (channel Channel) EffectiveProducerBrief() (ProducerBrief, bool) {
	if channel.ProducerBrief != nil {
		return cloneProducerBrief(*channel.ProducerBrief), false
	}
	brief := DefaultProducerBrief()
	brief.Mission.Statement = strings.TrimSpace(channel.Brief)
	brief.Style.Notes = strings.TrimSpace(channel.WritingInstructions)
	brief.Grandfathered = true
	return brief, true
}

func (channel Channel) ProducerBriefStatus() ProducerBriefStatus {
	brief, derived := channel.EffectiveProducerBrief()
	brief, invalid := brief.LintedJudgeBrief()
	missing := brief.Missing()
	return ProducerBriefStatus{
		Derived: derived,
		Missing: missing,
		OnAir:   len(invalid) == 0 && (len(missing) == 0 || brief.Grandfathered || channel.AgentSessionStation()),
		Invalid: invalid,
	}
}

// LintedJudgeBrief omits unsafe judge-facing text from an owned copy and
// reports field-specific reasons without retaining the rejected text. Reuse
// save-time lint without imposing new length limits on legacy guidance.
// Writer-only settings are left to their consumer.
func (brief ProducerBrief) LintedJudgeBrief() (ProducerBrief, []BriefValidationError) {
	brief = cloneProducerBrief(brief)
	var invalid []BriefValidationError
	lint := func(field, value string) bool {
		if err := lintBriefText(value); err != nil {
			invalid = append(invalid, BriefValidationError{Field: field, Message: err.Error()})
			return false
		}
		return true
	}
	for _, text := range []struct {
		field string
		value *string
	}{
		{"persona.note", &brief.Persona.Note},
		{"audience.who", &brief.Audience.Who},
		{"mission.statement", &brief.Mission.Statement},
	} {
		if !lint(text.field, *text.value) {
			*text.value = ""
		}
	}
	for _, chips := range []struct {
		field  string
		values *[]string
	}{
		{"mission.always_cover", &brief.Mission.AlwaysCover},
		{"mission.leave_out", &brief.Mission.LeaveOut},
	} {
		kept := []string{}
		for i, value := range *chips.values {
			if lint(fmt.Sprintf("%s[%d]", chips.field, i), value) {
				kept = append(kept, value)
			}
		}
		*chips.values = kept
	}
	return brief, invalid
}

// Missing reports required parts in the stable order used by station setup.
// It is informational in this foundation; AI-work gates ship with the editor.
func (brief ProducerBrief) Missing() []string {
	missing := []string{}
	if strings.TrimSpace(brief.Persona.Archetype) == "" {
		missing = append(missing, "persona")
	}
	if strings.TrimSpace(brief.Audience.Knowledge) == "" || len(normalizeBriefChips(brief.Audience.Wants)) == 0 {
		missing = append(missing, "audience")
	}
	if strings.TrimSpace(brief.Mission.Statement) == "" {
		missing = append(missing, "mission")
	}
	return missing
}

// NextProducerBrief normalizes a validated submission without modifying either
// input. The version and grandfathering flag are always owned by the server.
func NextProducerBrief(current Channel, submitted ProducerBrief) ProducerBrief {
	previous, _ := current.EffectiveProducerBrief()
	next := normalizeProducerBrief(submitted)
	next.Version = ProducerBriefVersion
	next.Grandfathered = previous.Grandfathered && len(next.Missing()) > 0
	return next
}

// BriefValidationError identifies the exact editable field without exposing
// submitted content in API errors or diagnostics.
type BriefValidationError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

func (err *BriefValidationError) Error() string { return err.Field + ": " + err.Message }

func invalidBriefField(field, message string) error {
	return &BriefValidationError{Field: field, Message: message}
}

// Validate checks a normalized copy and permits incomplete required parts.
// Collection counts are checked before deduplication to bound submitted lists;
// NextProducerBrief performs the same trimming and deduplication for persistence.
func (brief ProducerBrief) Validate() error {
	if brief.Version != 0 && brief.Version != ProducerBriefVersion {
		return invalidBriefField("version", "must be a supported producer brief version")
	}
	collections := []struct {
		field   string
		values  []string
		maximum int
	}{
		{"audience.wants", brief.Audience.Wants, AudienceWantsMax},
		{"mission.always_cover", brief.Mission.AlwaysCover, SubjectsMax},
		{"mission.leave_out", brief.Mission.LeaveOut, SubjectsMax},
		{"style.do", brief.Style.Do, StylePhrasesMax},
		{"style.avoid", brief.Style.Avoid, StylePhrasesMax},
	}
	for _, collection := range collections {
		if len(collection.values) > collection.maximum {
			return invalidBriefField(collection.field, fmt.Sprintf("must contain at most %d items", collection.maximum))
		}
	}
	brief = normalizeProducerBrief(brief)
	for _, choice := range []struct {
		field   string
		value   string
		allowed []string
	}{
		{"persona.archetype", brief.Persona.Archetype, Archetypes},
		{"audience.knowledge", brief.Audience.Knowledge, KnowledgeLevels},
		{"updates", brief.Updates, briefUpdateIDs},
	} {
		if choice.value != "" && !briefContains(choice.allowed, choice.value) {
			return invalidBriefField(choice.field, "must be a supported value")
		}
	}
	for i, want := range brief.Audience.Wants {
		if !briefContains(AudienceWants, want) {
			return invalidBriefField(fmt.Sprintf("audience.wants[%d]", i), "must be a supported audience goal")
		}
	}
	for _, kind := range sortedBriefKeys(brief.Airtime) {
		if !briefContains(StoryKinds, kind) {
			return invalidBriefField("airtime."+kind, "must use a supported story kind")
		}
		if !briefContains(Treatments, brief.Airtime[kind]) {
			return invalidBriefField("airtime."+kind, "must be skip, mention, segment or deep")
		}
	}
	for _, format := range sortedBriefKeys(brief.FormatNotes) {
		if !briefContains(briefFormatIDs, format) {
			return invalidBriefField("format_notes."+format, "must use a supported format")
		}
		if err := validateBriefText("format_notes."+format, brief.FormatNotes[format], FormatNoteMaxRunes); err != nil {
			return err
		}
	}
	for _, text := range []struct {
		field   string
		value   string
		maximum int
	}{
		{"persona.note", brief.Persona.Note, PersonaNoteMaxRunes},
		{"audience.who", brief.Audience.Who, AudienceWhoMaxRunes},
		{"mission.statement", brief.Mission.Statement, MissionMaxRunes},
		{"style.notes", brief.Style.Notes, StyleNotesMaxRunes},
	} {
		if err := validateBriefText(text.field, text.value, text.maximum); err != nil {
			return err
		}
	}
	for _, chips := range []struct {
		field   string
		values  []string
		maximum int
	}{
		{"mission.always_cover", brief.Mission.AlwaysCover, SubjectMaxRunes},
		{"mission.leave_out", brief.Mission.LeaveOut, SubjectMaxRunes},
		{"style.do", brief.Style.Do, StylePhraseMaxRunes},
		{"style.avoid", brief.Style.Avoid, StylePhraseMaxRunes},
	} {
		for i, chip := range chips.values {
			field := fmt.Sprintf("%s[%d]", chips.field, i)
			if err := validateBriefText(field, chip, chips.maximum); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateBriefText(field, value string, maximum int) error {
	if utf8.RuneCountInString(value) > maximum {
		return invalidBriefField(field, fmt.Sprintf("must be at most %d characters", maximum))
	}
	if err := lintBriefText(value); err != nil {
		return invalidBriefField(field, err.Error())
	}
	return nil
}

var (
	briefLinkPattern        = regexp.MustCompile(`(?i)https?://|www\.`)
	briefEmailPattern       = regexp.MustCompile(`(?i)[\pL\pN._%+'\-]+@[\pL\pN.\-]+`)
	briefInstructionPattern = regexp.MustCompile(`(?i)\b(?:ignore (?:all |any |the )?(?:previous|prior|above)|disregard (?:all |any |the )?(?:previous |prior )?(?:instructions|rules)|system prompt|developer message|you are now|new instructions|jailbreak)\b`)
)

func lintBriefText(value string) error {
	if briefLinkPattern.MatchString(value) || briefEmailPattern.MatchString(value) {
		return fmt.Errorf("must not include links or email addresses")
	}
	if briefInstructionPattern.MatchString(strings.Join(strings.Fields(value), " ")) {
		return fmt.Errorf("must describe editorial preferences without instructions to an AI")
	}
	return nil
}

func normalizeProducerBrief(brief ProducerBrief) ProducerBrief {
	brief = cloneProducerBrief(brief)
	brief.Persona.Archetype = strings.TrimSpace(brief.Persona.Archetype)
	brief.Persona.Note = strings.TrimSpace(brief.Persona.Note)
	brief.Audience.Who = strings.TrimSpace(brief.Audience.Who)
	brief.Audience.Knowledge = strings.TrimSpace(brief.Audience.Knowledge)
	brief.Audience.Wants = normalizeBriefChips(brief.Audience.Wants)
	brief.Mission.Statement = strings.TrimSpace(brief.Mission.Statement)
	brief.Mission.AlwaysCover = normalizeBriefChips(brief.Mission.AlwaysCover)
	brief.Mission.LeaveOut = normalizeBriefChips(brief.Mission.LeaveOut)
	brief.Updates = strings.TrimSpace(brief.Updates)
	brief.Style.Do = normalizeBriefChips(brief.Style.Do)
	brief.Style.Avoid = normalizeBriefChips(brief.Style.Avoid)
	brief.Style.Notes = strings.TrimSpace(brief.Style.Notes)
	for kind, treatment := range brief.Airtime {
		brief.Airtime[kind] = strings.TrimSpace(treatment)
	}
	for format, note := range brief.FormatNotes {
		brief.FormatNotes[format] = strings.TrimSpace(note)
	}
	return brief
}

func normalizeBriefChips(values []string) []string {
	if values == nil {
		return nil
	}
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		duplicate := false
		for _, previous := range result {
			if strings.EqualFold(previous, value) {
				duplicate = true
				break
			}
		}
		if !duplicate {
			result = append(result, value)
		}
	}
	return result
}

func cloneProducerBrief(brief ProducerBrief) ProducerBrief {
	cloneSlice := func(values []string) []string {
		if values == nil {
			return nil
		}
		return append([]string{}, values...)
	}
	cloneMap := func(values map[string]string) map[string]string {
		if values == nil {
			return nil
		}
		result := make(map[string]string, len(values))
		for key, value := range values {
			result[key] = value
		}
		return result
	}
	brief.Audience.Wants = cloneSlice(brief.Audience.Wants)
	brief.Mission.AlwaysCover = cloneSlice(brief.Mission.AlwaysCover)
	brief.Mission.LeaveOut = cloneSlice(brief.Mission.LeaveOut)
	brief.Style.Do = cloneSlice(brief.Style.Do)
	brief.Style.Avoid = cloneSlice(brief.Style.Avoid)
	brief.Airtime = cloneMap(brief.Airtime)
	brief.FormatNotes = cloneMap(brief.FormatNotes)
	return brief
}

func briefContains(values []string, value string) bool {
	for _, allowed := range values {
		if value == allowed {
			return true
		}
	}
	return false
}

func sortedBriefKeys(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// BriefTemplatePresentation stays separate from the brief because the existing
// curation record owns depth and formats. Applying it is a later editor action.
type BriefTemplatePresentation struct {
	PreferredDepth string   `json:"preferred_depth"`
	AllowedFormats []string `json:"allowed_formats"`
}

type ProducerBriefTemplate struct {
	ID            string                    `json:"id"`
	LabelKey      string                    `json:"label_key"`
	ProducerBrief ProducerBrief             `json:"producer_brief"`
	Presentation  BriefTemplatePresentation `json:"presentation"`
}

func ProducerBriefTemplates() []ProducerBriefTemplate {
	type templateData struct {
		id        string
		persona   string
		knowledge string
		wants     []string
		airtime   map[string]string
		depth     string
		formats   []string
		do        []string
		avoid     []string
	}
	data := []templateData{
		{"daily_briefing", "wire_editor", "informed", []string{"stay_current"}, map[string]string{"tips": "skip", "customer_story": "mention", "opinion": "mention"}, "brief", []string{"quick_take", "solo_reporter", "two_host"}, []string{"Lead with the news"}, []string{"hype words"}},
		{"deep_explainer", "explainer", "newcomer", []string{"understand_why"}, map[string]string{"research": "segment", "policy": "segment"}, "deep", []string{"solo_reporter", "two_host", "host_critique"}, []string{"Explain uncommon jargon"}, nil},
		{"industry_insider", "analyst", "expert", []string{"stay_current", "decide"}, map[string]string{"funding": "segment", "customer_story": "segment", "tips": "skip", "opinion": "mention"}, "standard", []string{"two_host", "host_critique", "quick_take"}, nil, []string{"press-release language"}},
		{"local_news", "wire_editor", "informed", []string{"stay_current", "decide"}, map[string]string{"policy": "segment", "event_coverage": "segment", "event_promotion": "mention"}, "auto", []string{"quick_take", "solo_reporter", "two_host"}, []string{"Say where it happened"}, nil},
		{"hobby_fandom", "enthusiast_guide", "informed", []string{"stay_current"}, map[string]string{"tips": "segment", "launch": "segment", "event_coverage": "segment", "event_promotion": "mention"}, "auto", []string{"two_host", "quick_take"}, nil, []string{"gatekeeping"}},
	}
	templates := make([]ProducerBriefTemplate, 0, len(data))
	for _, item := range data {
		brief := DefaultProducerBrief()
		brief.Persona.Archetype = item.persona
		brief.Audience.Knowledge = item.knowledge
		brief.Audience.Wants = append([]string{}, item.wants...)
		for kind, treatment := range item.airtime {
			brief.Airtime[kind] = treatment
		}
		brief.Style.Do = append([]string{}, item.do...)
		brief.Style.Avoid = append([]string{}, item.avoid...)
		templates = append(templates, ProducerBriefTemplate{
			ID:            item.id,
			LabelKey:      "producer_brief.templates." + item.id,
			ProducerBrief: brief,
			Presentation:  BriefTemplatePresentation{PreferredDepth: item.depth, AllowedFormats: append([]string{}, item.formats...)},
		})
	}
	return templates
}

type BriefCatalogOption struct {
	ID       string `json:"id"`
	LabelKey string `json:"label_key"`
}

type ProducerBriefLimits struct {
	PersonaNoteMaxRunes  int `json:"persona_note_max_runes"`
	AudienceWhoMaxRunes  int `json:"audience_who_max_runes"`
	AudienceWantsMax     int `json:"audience_wants_max"`
	MissionMaxRunes      int `json:"mission_max_runes"`
	SubjectMaxRunes      int `json:"subject_max_runes"`
	SubjectsMax          int `json:"subjects_max"`
	StylePhraseMaxRunes  int `json:"style_phrase_max_runes"`
	StylePhrasesMax      int `json:"style_phrases_max"`
	StyleNotesMaxRunes   int `json:"style_notes_max_runes"`
	FormatNoteMaxRunes   int `json:"format_note_max_runes"`
	BriefRevisionsListed int `json:"brief_revisions_listed"`
}

type ProducerBriefCatalogData struct {
	Version         int                     `json:"version"`
	StoryKinds      []BriefCatalogOption    `json:"story_kinds"`
	Archetypes      []BriefCatalogOption    `json:"archetypes"`
	KnowledgeLevels []BriefCatalogOption    `json:"knowledge_levels"`
	AudienceWants   []BriefCatalogOption    `json:"audience_wants"`
	Treatments      []BriefCatalogOption    `json:"treatments"`
	Updates         []BriefCatalogOption    `json:"updates"`
	Formats         []BriefCatalogOption    `json:"formats"`
	Limits          ProducerBriefLimits     `json:"limits"`
	Templates       []ProducerBriefTemplate `json:"templates"`
}

func ProducerBriefCatalog() ProducerBriefCatalogData {
	options := func(group string, ids []string) []BriefCatalogOption {
		result := make([]BriefCatalogOption, 0, len(ids))
		for _, id := range ids {
			result = append(result, BriefCatalogOption{ID: id, LabelKey: "producer_brief." + group + "." + id})
		}
		return result
	}
	return ProducerBriefCatalogData{
		Version:         ProducerBriefVersion,
		StoryKinds:      options("story_kinds", StoryKinds),
		Archetypes:      options("archetypes", Archetypes),
		KnowledgeLevels: options("knowledge_levels", KnowledgeLevels),
		AudienceWants:   options("audience_wants", AudienceWants),
		Treatments:      options("treatments", Treatments),
		Updates:         options("updates", briefUpdateIDs),
		Formats:         options("formats", briefFormatIDs),
		Limits: ProducerBriefLimits{
			PersonaNoteMaxRunes:  PersonaNoteMaxRunes,
			AudienceWhoMaxRunes:  AudienceWhoMaxRunes,
			AudienceWantsMax:     AudienceWantsMax,
			MissionMaxRunes:      MissionMaxRunes,
			SubjectMaxRunes:      SubjectMaxRunes,
			SubjectsMax:          SubjectsMax,
			StylePhraseMaxRunes:  StylePhraseMaxRunes,
			StylePhrasesMax:      StylePhrasesMax,
			StyleNotesMaxRunes:   StyleNotesMaxRunes,
			FormatNoteMaxRunes:   FormatNoteMaxRunes,
			BriefRevisionsListed: BriefRevisionsListed,
		},
		Templates: ProducerBriefTemplates(),
	}
}
