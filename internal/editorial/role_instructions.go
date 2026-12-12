package editorial

import (
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

type AIRoleDescription struct {
	ID                           domain.AIRole          `json:"id"`
	Label                        string                 `json:"label"`
	Description                  string                 `json:"description"`
	CoreInstructions             string                 `json:"core_instructions"`
	InstructionVariants          []AIInstructionVariant `json:"instruction_variants"`
	AdditionalInstructionsPrefix string                 `json:"additional_instructions_prefix"`
	AdditionalInstructionsSuffix string                 `json:"additional_instructions_suffix"`
}

type AIInstructionVariant struct {
	ID               string `json:"id"`
	Label            string `json:"label"`
	CoreInstructions string `json:"core_instructions"`
	RuntimeNote      string `json:"runtime_note,omitempty"`
}

func AIRoles() []AIRoleDescription {
	roles := []AIRoleDescription{
		{ID: domain.RoleWriter, Label: "Writer", Description: "Writes the conversation", CoreInstructions: dialogueInstructions + "\n\nCreator document generation:\n" + creatorDocumentInstructions},
		{ID: domain.RoleReviewer, Label: "Reviewer", Description: "Checks it against the sources", CoreInstructions: reviewInstructions},
		{ID: domain.RoleGrouping, Label: "Story grouping", Description: "Groups stories around a common question", CoreInstructions: frameAssessmentInstructions + frameReviewInstructions},
		{ID: domain.RoleSegue, Label: "Segues", Description: "Introduces the next conversation", CoreInstructions: transitionInstructions},
		{ID: domain.RoleAssistant, Label: "Station assistant", Description: "Helps configure a station", CoreInstructions: stationSetupInstructions},
		{ID: domain.RoleMatcher, Label: "Story matching", Description: "Decides which story a new article belongs to", CoreInstructions: providers.MatcherCoreInstructions},
		{ID: domain.RoleJudge, Label: "Story judge", Description: "Decides if and how long a story airs", CoreInstructions: providers.JudgeCoreInstructions},
	}
	for i := range roles {
		roles[i].CoreInstructions += "\n\n" + providers.AdditionalInstructionBoundary
		roles[i].InstructionVariants = instructionVariants(roles[i].ID)
		roles[i].AdditionalInstructionsPrefix = providers.AdditionalInstructionsPrefix
		roles[i].AdditionalInstructionsSuffix = providers.AdditionalInstructionsSuffix
	}
	return roles
}

func instructionVariants(role domain.AIRole) []AIInstructionVariant {
	switch role {
	case domain.RoleWriter:
		return []AIInstructionVariant{
			{ID: "story", Label: "Story", CoreInstructions: dialogueInstructions, RuntimeNote: "Each story adds station format rules, an evidence-sensitive depth and word target, and saved station instructions before your instructions. Agent-session and grouped-story explanations add their own rules. Story evidence, cast and response schema are sent separately."},
			{ID: "creator", Label: "Creator document", CoreInstructions: creatorDocumentInstructions, RuntimeNote: "Each creator document adds station format rules, an evidence-sensitive depth and word target, and saved station instructions before your instructions. The exact authored document revision, cast and response schema are sent separately."},
		}
	case domain.RoleReviewer:
		return []AIInstructionVariant{
			{ID: "story", Label: "Story", CoreInstructions: reviewInstructions, RuntimeNote: "Each story review adds station format rules and an evidence coverage checklist before your instructions. Agent-session and grouped-story reviews add their own rules. Length targets and saved station writing instructions are excluded. Evidence, dialogue and response schema are sent separately."},
			{ID: "creator", Label: "Creator document", CoreInstructions: reviewInstructions, RuntimeNote: "Each creator document review adds station format rules, an evidence coverage checklist and authored-document fidelity rules before your instructions. Length targets and saved station writing instructions are excluded. The exact document revision, dialogue and response schema are sent separately."},
		}
	case domain.RoleGrouping:
		return []AIInstructionVariant{
			{ID: "assessment", Label: "Assessment", CoreInstructions: frameAssessmentInstructions},
			{ID: "review", Label: "Review", CoreInstructions: frameAssessmentInstructions + frameReviewInstructions},
		}
	case domain.RoleSegue:
		return []AIInstructionVariant{{ID: "segue", Label: "Segue", CoreInstructions: transitionInstructions}}
	case domain.RoleAssistant:
		return []AIInstructionVariant{{ID: "setup", Label: "Station setup", CoreInstructions: stationSetupInstructions}}
	case domain.RoleMatcher:
		return []AIInstructionVariant{{ID: "matching", Label: "Story matching", CoreInstructions: providers.MatcherCoreInstructions + "\n\n" + StoryMatchingInstructions}}
	case domain.RoleJudge:
		return []AIInstructionVariant{{ID: "judgment", Label: "Story judgment", CoreInstructions: providers.JudgeCoreInstructions + "\n\n" + StoryJudgePrompt}}
	}
	return nil
}
