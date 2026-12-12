package editorial

import (
	"context"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

func TestAIRoleInstructionVariantsPreserveTaskRulesAndLegacyCore(t *testing.T) {
	roles := AIRoles()
	if len(roles) != len(domain.TextRoles()) {
		t.Fatal("an operation has no prompt metadata")
	}
	legacy := map[domain.AIRole]string{
		domain.RoleWriter:    dialogueInstructions + "\n\nCreator document generation:\n" + creatorDocumentInstructions,
		domain.RoleReviewer:  reviewInstructions,
		domain.RoleGrouping:  frameAssessmentInstructions + frameReviewInstructions,
		domain.RoleSegue:     transitionInstructions,
		domain.RoleAssistant: stationSetupInstructions,
		domain.RoleMatcher:   providers.MatcherCoreInstructions,
		domain.RoleJudge:     providers.JudgeCoreInstructions,
	}
	want := map[domain.AIRole]map[string]string{
		domain.RoleWriter:    {"story": dialogueInstructions, "creator": creatorDocumentInstructions},
		domain.RoleReviewer:  {"story": reviewInstructions, "creator": reviewInstructions},
		domain.RoleGrouping:  {"assessment": frameAssessmentInstructions, "review": frameAssessmentInstructions + frameReviewInstructions},
		domain.RoleSegue:     {"segue": transitionInstructions},
		domain.RoleAssistant: {"setup": stationSetupInstructions},
		domain.RoleMatcher:   {"matching": providers.MatcherCoreInstructions + "\n\n" + StoryMatchingInstructions},
		domain.RoleJudge:     {"judgment": providers.JudgeCoreInstructions + "\n\n" + StoryJudgeRequest(domain.DefaultChannel(), domain.Story{}).Instructions},
	}
	for _, role := range roles {
		t.Run(string(role.ID), func(t *testing.T) {
			if role.CoreInstructions != legacy[role.ID]+"\n\n"+providers.AdditionalInstructionBoundary {
				t.Fatal("legacy core instructions changed")
			}
			if role.AdditionalInstructionsPrefix != providers.AdditionalInstructionsPrefix || role.AdditionalInstructionsSuffix != providers.AdditionalInstructionsSuffix {
				t.Fatal("instruction preview uses different administrator delimiters")
			}
			if len(role.InstructionVariants) != len(want[role.ID]) {
				t.Fatal("missing request variants", role.InstructionVariants)
			}
			seen := map[string]bool{}
			for _, variant := range role.InstructionVariants {
				if seen[variant.ID] || variant.Label == "" || want[role.ID][variant.ID] == "" || variant.CoreInstructions != want[role.ID][variant.ID] {
					t.Fatal("prompt preview does not identify one exact task core", variant)
				}
				seen[variant.ID] = true
				if strings.Contains(variant.CoreInstructions, providers.AdditionalInstructionBoundary) {
					t.Fatal("empty administrator additions would duplicate the instruction boundary")
				}
				if role.ID == domain.RoleWriter || role.ID == domain.RoleReviewer {
					for _, phrase := range []string{"before your instructions", "sent separately"} {
						if !strings.Contains(variant.RuntimeNote, phrase) {
							t.Fatal("dynamic request guidance was presented as a complete sent prompt", variant)
						}
					}
				}
			}
		})
	}
}

func TestAIRoleCreatorPreviewSeparatesActualCoreFromRuntimeGuidance(t *testing.T) {
	channel := domain.DefaultChannel()
	writer := &formatWriter{format: domain.FormatDiscussion, host: "jules"}
	p := &Producer{Text: writer}
	document := domain.StoryDocument{ID: "document", Revision: 3, Content: domain.StoryDocumentContent{Title: "Authored experiment", Markdown: "The document describes a limited experiment. Its limitations remain unresolved."}}
	if _, err := p.GenerateCreatorDocument(context.Background(), channel, document); err != nil {
		t.Fatal(err)
	}
	if len(writer.requests) != 2 {
		t.Fatal("creator fixture did not exercise writer and review")
	}
	for i, id := range []domain.AIRole{domain.RoleWriter, domain.RoleReviewer} {
		var preview AIInstructionVariant
		for _, role := range AIRoles() {
			if role.ID == id {
				for _, variant := range role.InstructionVariants {
					if variant.ID == "creator" {
						preview = variant
					}
				}
			}
		}
		actual := writer.requests[i].Instructions
		if preview.CoreInstructions == "" || !strings.HasPrefix(actual, preview.CoreInstructions) || actual == preview.CoreInstructions || preview.RuntimeNote == "" {
			t.Fatal("creator preview is a composite or hides runtime guidance", id, preview, actual)
		}
		if strings.Contains(preview.CoreInstructions, "Creator document generation:") {
			t.Fatal("documentation heading entered an exact request preview")
		}
	}
}
