package editorial

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial/limits"
	"github.com/AntSan813/rill/internal/providers"
)

func presentationInstructions(channel domain.Channel) string {
	formats, _ := json.Marshal(channel.CurationSettings().AllowedFormats)
	return fmt.Sprintf(` Presentation policy v2: Choose exactly one format from allowed_formats %s: these are the formats that fit this story's weight and evidence. Return format_reason: one sentence, at most 200 characters, naming the story or evidence property that decided it (for example "single short report, one clear point" or "two outlets with competing claims worth talking through"). When two formats fit equally well, prefer one not in recent_formats; never choose a worse fit for variety.
quick_take: the narrator alone, 45–75 seconds. One clear point: what happened, the single most useful supported detail, and why it matters or what is unknown. No banter.
solo_reporter (Explainer): the narrator alone, in natural paragraphs split into turns: a hook, what happened, why it matters, what is still unknown.
two_host (Conversation): both hosts develop the explanation together, with useful follow-ups and evidence-grounded answers.
host_critique: the first host explains the evidence; the second examines its reasoning, limits or implications, without manufactured disagreement or invented counterclaims.
The narrator is the host whose id is %s. One-voice formats never address or mention an absent co-host. Every format uses only the saved cast. Questions or critique never replace the supported core statement or reported response.`, formats, channel.Narrator().ID)
}

// schemaForChannel lets structured output name only the cast, the allowed
// formats and the citable reports. The input also carries look-alike ids
// (station source_ids, prior coverage, frame members), and one stray citation
// fails the whole preparation.
func schemaForChannel(channel domain.Channel, citationIDs []string, policy string) json.RawMessage {
	var schema map[string]any
	_ = json.Unmarshal(schemaForHosts(channel.Hosts), &schema)
	schema["required"] = []string{"turns", "format"}
	properties := schema["properties"].(map[string]any)
	if writingPolicies[policy].formatReason {
		schema["required"] = []string{"format", "format_reason", "turns"}
		properties["format_reason"] = map[string]any{"type": "string"}
	}
	properties["format"] = map[string]any{"type": "string", "enum": channel.CurationSettings().AllowedFormats}
	if citable := domain.Unique(citationIDs); len(citable) != 0 {
		turn := properties["turns"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)
		turn["source_ids"].(map[string]any)["items"] = map[string]any{"type": "string", "enum": citable}
	}
	raw, _ := json.Marshal(schema)
	return raw
}

func validateGeneratedDialogue(dialogue *providers.Dialogue, channel domain.Channel, citationIDs []string, _ string) error {
	policy := channel.CurationSettings()
	if !policy.ValidPresentation() || len(channel.Hosts) != 2 {
		return providers.Rejection("generated station formats need supported settings and exactly two configured hosts")
	}
	// Older adapters/fixtures returned only turns. A sole allowed format is
	// unambiguous; multiple choices require an explicit structured selection.
	if dialogue.Format == "" && len(policy.AllowedFormats) == 1 {
		dialogue.Format = policy.AllowedFormats[0]
	}
	if !slices.Contains(policy.AllowedFormats, dialogue.Format) {
		return providers.Rejection("dialogue selected a format the station does not allow")
	}
	hosts := channel.Hosts
	switch dialogue.Format {
	case domain.FormatExplainer:
		hosts = []domain.Host{channel.Narrator()}
	case domain.FormatQuickTake:
		// A quick take has one voice, which can be either saved host. Select
		// that cast member, then apply the same citation/participation rules.
		if len(dialogue.Turns) > 0 {
			for _, host := range hosts {
				if host.ID == dialogue.Turns[0].HostID {
					hosts = []domain.Host{host}
					break
				}
			}
		}
	}
	dialogue.FormatReason = strings.Join(strings.Fields(dialogue.FormatReason), " ")
	if reason := []rune(dialogue.FormatReason); len(reason) > limits.FormatReasonMaxRunes {
		dialogue.FormatReason = string(reason[:limits.FormatReasonMaxRunes])
	}
	return validateDialogueCitations(dialogue.Turns, hosts, citationIDs)
}
