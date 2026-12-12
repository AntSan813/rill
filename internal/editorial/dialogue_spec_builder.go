package editorial

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial/limits"
	"github.com/AntSan813/rill/internal/providers"
)

// ErrUnsupportedDialogueInput distinguishes frames/authored documents from
// automatic story briefs in offline current-policy comparisons.
var ErrUnsupportedDialogueInput = errors.New("current writing policy supports story briefs only")

// newDialogueSpec is the single spec constructor for every production writer
// path and offline current-policy reconstruction. Frozen specs bypass it.
func newDialogueSpec(channel domain.Channel, input any, citations []string, maxWords int, instructions, reviewInstruction, storyID string) (DialogueSpec, error) {
	if !channel.CurationSettings().ValidPresentation() || len(channel.Hosts) != 2 {
		return DialogueSpec{}, providers.Rejection("generated station formats need supported settings and exactly two configured hosts")
	}
	if writingPolicies[WritingPolicyVersion].formatReason {
		reviewInstruction += " A quick_take is deliberately 45–75 seconds: approve it when it accurately carries the core supported point; do not require secondary details, responses or background that a fuller format would include."
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return DialogueSpec{}, err
	}
	return DialogueSpec{Channel: channel, Input: raw, CitationIDs: citations, MaxWords: maxWords, MaxTurns: limits.MaxScriptTurns, VisibleOutputTokens: dialogueVisibleOutputTokens(maxWords), Instructions: instructions, ReviewInstructions: reviewInstruction, StoryID: storyID, WritingEvidenceVersion: WritingPolicyVersion}, nil
}

// storyDialogueSpec owns both the bounded story input and its policy text.
// Production and the evaluator must never reconstruct these independently.
func storyDialogueSpec(brief providers.Brief, short bool) (DialogueSpec, providers.Brief, error) {
	submitted := boundedWritingBrief(brief)
	plan := planStory(planInput{Channel: brief.Channel, Sources: submitted.Story.Sources, Judgment: brief.Judgment, DeveloperShort: short})
	submitted.Channel, submitted.MaxWords = plan.writingChannel(brief.Channel), plan.MaxWords
	citations := []string{}
	for _, report := range submitted.Story.Sources {
		citations = append(citations, report.ID)
	}
	for _, memory := range submitted.Memories {
		for _, report := range memory.Sources {
			citations = append(citations, report.ID)
		}
	}
	review := reviewInstructions
	if brief.Channel.AgentSessionStation() {
		review += agentDialogueInstructions
	}
	spec, err := newDialogueSpec(submitted.Channel, submitted, citations, plan.MaxWords, instructionsForChannel(submitted.Channel)+" "+plan.guidance(brief.Channel), review+presentationInstructions(submitted.Channel)+" "+reviewExplanation(), brief.Story.ID)
	spec.Length = plan.lengthRecord(0)
	return spec, submitted, err
}

func storyBriefFromSpec(spec DialogueSpec) (providers.Brief, error) {
	var kind struct {
		Story    *domain.Story   `json:"story"`
		Target   json.RawMessage `json:"target"`
		Document json.RawMessage `json:"document"`
	}
	if err := json.Unmarshal(spec.Input, &kind); err != nil {
		return providers.Brief{}, fmt.Errorf("decode frozen writer input: %w", err)
	}
	if kind.Story == nil || len(kind.Target) > 0 || len(kind.Document) > 0 {
		return providers.Brief{}, ErrUnsupportedDialogueInput
	}
	var brief providers.Brief
	if err := json.Unmarshal(spec.Input, &brief); err != nil {
		return brief, err
	}
	// The spec freezes the exact writing cast and settings; old fixture inputs
	// may omit the duplicate channel inside the brief.
	brief.Channel = spec.Channel
	return brief, nil
}

// CurrentDialogueSpec rebuilds only automatic story briefs using the same
// production builder. It never reads a store or calls a provider.
func CurrentDialogueSpec(spec DialogueSpec) (DialogueSpec, error) {
	brief, err := storyBriefFromSpec(spec)
	if err != nil {
		return DialogueSpec{}, err
	}
	// Preserve the explicitly frozen developer brake; never infer it from a
	// small old station cap or evidence-constrained ceiling.
	short := spec.Length != nil && spec.Length.Cap == "developer"
	current, _, err := storyDialogueSpec(brief, short)
	return current, err
}

type DialoguePlanMetadata struct {
	Evidence, Weight, LongForm string
	ShortlistSize              int
}

// DialoguePlan classifies only the bounded frozen reporting. It leaves every
// request and stored ceiling untouched when reporting a frozen comparison arm.
func DialoguePlan(spec DialogueSpec) (DialoguePlanMetadata, error) {
	brief, err := storyBriefFromSpec(spec)
	if err != nil {
		return DialoguePlanMetadata{}, err
	}
	brief = boundedWritingBrief(brief)
	short := spec.Length != nil && spec.Length.Cap == "developer"
	plan := planStory(planInput{Channel: spec.Channel, Sources: brief.Story.Sources, Judgment: brief.Judgment, DeveloperShort: short})
	return DialoguePlanMetadata{Evidence: string(plan.Evidence), Weight: plan.Weight, LongForm: plan.LongForm, ShortlistSize: len(spec.Channel.CurationSettings().AllowedFormats)}, nil
}
