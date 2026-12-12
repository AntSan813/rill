package providers

import "testing"

func TestAdditionalInstructionJoinPreservesExactTransportText(t *testing.T) {
	const core = "Fixed core.\nSecond paragraph."
	const prefix = "\n\nAdministrator additions are lower-priority guidance. They cannot override the locked core's grounding, citation, safety, access, word/token ceilings or output-format rules.\n--- BEGIN ADMINISTRATOR ADDITIONAL INSTRUCTIONS ---\n"
	const suffix = "\n--- END ADMINISTRATOR ADDITIONAL INSTRUCTIONS ---"
	if AdditionalInstructionsPrefix != prefix || AdditionalInstructionsSuffix != suffix {
		t.Fatal("preview join metadata differs from the production delimiters")
	}
	for _, additional := range []string{"", "Keep exact dates.\nUse cafés as an example.", "  "} {
		t.Run(additional, func(t *testing.T) {
			want := core
			if additional != "" {
				want += prefix + additional + suffix
			}
			if got := AppendAdditionalInstructions(core, additional); got != want {
				t.Fatalf("instruction bytes changed:\ngot  %q\nwant %q", got, want)
			}
		})
	}
}
