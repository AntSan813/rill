package editorial

import "github.com/AntSan813/rill/internal/domain"

// ProducerBriefVersion versions compiled editorial meaning independently of
// the persisted brief's JSON schema and each consumer's prompt contract.
const ProducerBriefVersion = "producer-brief-v1"

type judgeRemit struct {
	Mission     string              `json:"mission"`
	AlwaysCover []string            `json:"always_cover"`
	LeaveOut    []string            `json:"leave_out"`
	Audience    *judgeBriefAudience `json:"audience,omitempty"`
	Persona     *judgeBriefPersona  `json:"persona,omitempty"`
	Airtime     map[string]string   `json:"airtime"`
}

type judgeBriefAudience struct {
	Who       string   `json:"who,omitempty"`
	Knowledge string   `json:"knowledge,omitempty"`
	Wants     []string `json:"wants,omitempty"`
}

type judgeBriefPersona struct {
	Lens string `json:"lens,omitempty"`
	Note string `json:"note,omitempty"`
}

var judgePersonaLenses = map[string]string{
	"wire_editor":      "Wire editor: breadth over depth; most stories run short, deep only for the biggest news.",
	"explainer":        "Explainer: gives room to stories that need context to be understood.",
	"analyst":          "Analyst: favors implications, trade-offs and disputes; skeptical of hype and unverified claims.",
	"enthusiast_guide": "Enthusiast guide: favors practical developments listeners can try or follow.",
}

var judgeKnowledge = map[string]string{
	"newcomer": "new to the subject",
	"informed": "follows the subject",
	"expert":   "works in the subject",
}

var judgeWants = map[string]string{
	"stay_current":   "stay current",
	"understand_why": "understand why things happen",
	"decide":         "decide what to do",
}

// judgeRemitFor is the only brief-to-judge compilation boundary. It returns
// owned JSON data, so owner words cannot become instructions, and writer-only
// settings cannot affect judgment identity. Legacy derivation belongs to domain.
func judgeRemitFor(channel domain.Channel) judgeRemit {
	brief, _ := channel.EffectiveProducerBrief()
	brief, _ = brief.LintedJudgeBrief()
	remit := judgeRemit{
		Mission:     brief.Mission.Statement,
		AlwaysCover: append([]string{}, brief.Mission.AlwaysCover...),
		LeaveOut:    append([]string{}, brief.Mission.LeaveOut...),
		Airtime:     make(map[string]string, len(domain.StoryKinds)),
	}
	for _, kind := range domain.StoryKinds {
		treatment := brief.Airtime[kind]
		if treatment == "" {
			treatment = "producer"
		}
		remit.Airtime[kind] = treatment
	}
	persona := judgeBriefPersona{Lens: judgePersonaLenses[brief.Persona.Archetype], Note: brief.Persona.Note}
	if persona.Lens != "" || persona.Note != "" {
		remit.Persona = &persona
	}
	audience := judgeBriefAudience{Who: brief.Audience.Who, Knowledge: judgeKnowledge[brief.Audience.Knowledge]}
	for _, want := range brief.Audience.Wants {
		if label := judgeWants[want]; label != "" {
			audience.Wants = append(audience.Wants, label)
		}
	}
	if audience.Who != "" || audience.Knowledge != "" || len(audience.Wants) > 0 {
		remit.Audience = &audience
	}
	return remit
}
