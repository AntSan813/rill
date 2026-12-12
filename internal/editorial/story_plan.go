package editorial

import (
	"fmt"
	"slices"
	"strings"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial/limits"
)

type evidenceClass string

const (
	evidenceThin   evidenceClass = "thin"
	evidenceNormal evidenceClass = "normal"
	evidenceRich   evidenceClass = "rich"
)

type planInput struct {
	Channel             domain.Channel
	Sources             []domain.Article
	Judgment            *domain.StoryJudgment
	CompleteExplanation bool
	DeveloperShort      bool
}

type storyPlan struct {
	Depth, Weight                                 string
	Evidence                                      evidenceClass
	EvidenceWords, EvidenceChars, CapturedSources int
	LongForm, LongFormWhy                         string
	MaxWords                                      int
	Cap                                           string
	Shortlist                                     []string
}

// planStory is the only writing-length policy. Evidence must already be scoped
// and bounded to exactly the current reporting the writer will receive.
func planStory(in planInput) storyPlan {
	evidence := evidenceProfile(in.Sources)
	plan := storyPlan{Depth: in.Channel.CurationSettings().PreferredDepth, Evidence: evidenceNormal,
		EvidenceWords: explanationEvidenceWords(in.Sources), EvidenceChars: evidence.characters,
		CapturedSources: evidence.capturedSources, LongForm: "not_permitted", Cap: "evidence"}
	if in.Judgment != nil && in.Judgment.Fit && in.Judgment.Weight != "skip" {
		plan.Weight = in.Judgment.Weight
	}
	if evidence.thin() {
		plan.Evidence = evidenceThin
	} else if evidence.rich() {
		plan.Evidence = evidenceRich
	}
	plan.MaxWords = max(limits.EvidenceFloorWords, limits.EvidenceWordMultiple*plan.EvidenceWords)
	if plan.MaxWords >= limits.ScriptWordCeiling {
		plan.MaxWords = limits.ScriptWordCeiling
		plan.Cap = "safety"
	}
	// The explicit developer brake retains its Brief guidance, independent of
	// the station's persisted preference or the judge's weight.
	if in.DeveloperShort {
		plan.Depth = "brief"
		if plan.MaxWords > limits.DeveloperShortWords {
			plan.MaxWords = limits.DeveloperShortWords
			plan.Cap = "developer"
		}
	}
	switch {
	case in.DeveloperShort:
		plan.LongFormWhy = "the developer's Short only setting is enabled"
	case plan.Depth == "brief" || plan.Depth == "standard":
		plan.LongFormWhy = "station depth is " + depthLabel(plan.Depth)
	case !evidence.rich():
		plan.LongFormWhy = "reporting is not rich enough"
	case plan.Weight == "mention":
		plan.LongFormWhy = "the story is mention weight"
	default:
		plan.LongForm = "permitted"
		if plan.Depth == "deep" || plan.Weight == "deep" {
			plan.LongForm = "preferred"
		}
		plan.LongFormWhy = fmt.Sprintf("rich reporting: %d full articles, %s characters", plan.CapturedSources, groupedNumber(plan.EvidenceChars))
	}
	plan.Shortlist = shortlist(plan, in.Channel.CurationSettings().AllowedFormats, in.CompleteExplanation)
	return plan
}

// Complete explanations (frames/authored documents) use the saved formats
// without quick takes; automatic stories use the weight/evidence preference table.
func shortlist(plan storyPlan, allowed []string, complete bool) []string {
	if complete {
		return writingFormats(allowed)
	}
	var preferred []string
	switch {
	case plan.Weight == "mention":
		preferred = []string{domain.FormatQuickTake}
	case plan.Evidence == evidenceThin && plan.Weight == "deep":
		preferred = []string{domain.FormatExplainer}
	case plan.Evidence == evidenceThin:
		preferred = []string{domain.FormatQuickTake}
	case plan.Depth == "brief" && plan.Weight == "deep":
		preferred = []string{domain.FormatExplainer, domain.FormatQuickTake}
	case plan.Depth == "brief":
		preferred = []string{domain.FormatQuickTake, domain.FormatExplainer}
	case plan.Weight == "deep":
		preferred = []string{domain.FormatDiscussion, domain.FormatExplainer, domain.FormatCritique}
	default:
		preferred = []string{domain.FormatExplainer, domain.FormatDiscussion, domain.FormatCritique}
	}
	result := []string{}
	for _, format := range preferred {
		if slices.Contains(allowed, format) {
			result = append(result, format)
		}
	}
	if len(result) != 0 {
		return result
	}
	for _, format := range allowed {
		if format != domain.FormatQuickTake {
			return []string{format}
		}
	}
	return []string{domain.FormatQuickTake}
}

func writingFormats(allowed []string) []string {
	result := []string{}
	for _, format := range allowed {
		if format != domain.FormatQuickTake {
			result = append(result, format)
		}
	}
	if len(result) == 0 {
		return []string{domain.FormatDiscussion}
	}
	return result
}

func (plan storyPlan) writingChannel(channel domain.Channel) domain.Channel {
	policy := channel.CurationSettings()
	policy.MaxSegmentSeconds, policy.LongFormSeconds = 0, 0
	policy.AllowedFormats = append([]string{}, plan.Shortlist...)
	policy.PreferredDepth = plan.Depth
	channel.Curation = &policy
	return channel
}

func depthLabel(depth string) string {
	if depth == "" {
		return "Auto"
	}
	return strings.ToUpper(depth[:1]) + depth[1:]
}
func (plan storyPlan) capReason() string {
	switch plan.Cap {
	case "safety":
		return "the ten-minute single-recording limit"
	case "developer":
		return "the developer's Short only setting"
	default:
		if plan.EvidenceWords*limits.EvidenceWordMultiple < limits.EvidenceFloorWords {
			return "room for a minimal supported explanation"
		}
		return "about twice the words of the supplied reporting"
	}
}
func (plan storyPlan) guidance(channel domain.Channel) string {
	depth := "Auto: follow the story; light or thinly sourced items are short, substantive ones get a complete explanation, and long-form only when permitted below."
	switch plan.Depth {
	case "brief":
		depth = "Brief: keep it short; prefer the quick take, and in fuller formats cover only the core statement, the response and the essential consequence."
	case "standard":
		depth = "Standard: a complete explanation of a few minutes; no long-form."
	case "deep":
		depth = "Deep: develop supported mechanisms, examples, trade-offs and uncertainties; prefer long-form when permitted."
	}
	weight := plan.Weight
	if weight == "" {
		weight = "not judged"
	}
	text := fmt.Sprintf("Length policy v1: You decide the length. Use as many words as the supported explanation needs and stop when it is complete; never pad, repeat, recap or invent to fill time. End on the last new point; do not add a closing turn that restates earlier turns. max_words (%d) is a hard ceiling: %s.\nStation depth: %s\nStory weight: %s. Long-form: %s (%s).\nTypical lengths at about 150 spoken words a minute: quick take 45–75 seconds; explainer, conversation and critique 2–4 minutes; long-form, when permitted, 5–10 minutes, only for stories with enough substance (mechanism, stakes, responses, open questions) to fill it without repetition.", plan.MaxWords, plan.capReason(), depth, weight, strings.ReplaceAll(plan.LongForm, "_", " "), plan.LongFormWhy)
	if plan.EvidenceWords < limits.EvidenceFloorWords {
		text += "\nExplain only supported context; do not invent background, responses, mechanisms or details."
	}
	text += "\n" + explanationCoverage
	if channel.WritingInstructions != "" {
		text += "\nStation instructions (style, depth and length guidance only; grounding, exact citations and max_words always take precedence):\n<station_instructions>" + quotedInstructions(channel.WritingInstructions) + "</station_instructions>"
	}
	return text
}
func (plan storyPlan) lengthRecord(words int) *domain.SegmentLength {
	limit := "10-minute limit"
	switch plan.Cap {
	case "evidence":
		limit = fmt.Sprintf("twice the %s words of reporting", groupedNumber(plan.EvidenceWords))
		if plan.EvidenceWords*limits.EvidenceWordMultiple < limits.EvidenceFloorWords {
			limit = "minimal explanation allowance"
		}
	case "developer":
		limit = "developer's Short only setting"
	}
	weight := plan.Weight
	if weight == "" {
		weight = "not judged"
	}
	reason := fmt.Sprintf("%s depth · %s · %s reporting (%d full articles, %s characters) · long-form %s · up to %s words (%s)", depthLabel(plan.Depth), weight, plan.Evidence, plan.CapturedSources, groupedNumber(plan.EvidenceChars), strings.ReplaceAll(plan.LongForm, "_", " "), groupedNumber(plan.MaxWords), limit)
	return &domain.SegmentLength{Depth: plan.Depth, Weight: plan.Weight, LongForm: plan.LongForm, Evidence: string(plan.Evidence), EvidenceChars: plan.EvidenceChars, WordCeiling: plan.MaxWords, Words: words, Cap: plan.Cap, Reason: reason}
}
