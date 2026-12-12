package editorial

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial/limits"
)

// A coverage checklist, not a claim extractor. The writer and reviewer must
// decide which elements the supplied evidence supports; absence is not license
// to invent a reply, consequence or uncertainty. Its version is part of the
// dialogue fingerprint; bump it when changing the target policy below.
const explanationCoverage = `Explanation brief v1: Before writing or approving, identify the story's core statement or action: who said or did what, what they actually asserted or changed, and when. Explain its substance, not merely that someone made a statement. Include the reported response or counterposition, with its actual reasoning and attribution, when the current evidence supplies one; do not invent a response or imply silence means agreement. Develop the useful supporting details (such as mechanism, scope, numbers, examples or limits) rather than listing headlines. Explain a supported practical consequence, distinguishing reported results from conditional implications, and preserve the material uncertainty or disputed point. A first-time listener should understand the statement, the response when available, and why the specifics matter. Reject substantive omissions of these supported elements even when the remaining claims are individually accurate. Prioritize the core statement and response over banter or peripheral background. Do not recite this checklist or enumerate missing information as filler. `

func quotedInstructions(value string) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

func explanationEvidenceWords(sources []domain.Article) int {
	words := 0
	for _, sentence := range uniqueEvidenceSentences(sources) {
		words += len(strings.Fields(sentence))
	}
	return words
}

// Repeated feed/capture sentences cannot buy more writing room. Observation
// dates, titles and related memories do not count as current evidence.
func uniqueEvidenceSentences(sources []domain.Article) []string {
	seen := map[string]bool{}
	var sentences []string
	add := func(sentence string) {
		normalized := strings.ToLower(strings.Join(strings.Fields(sentence), " "))
		if normalized != "" && !seen[normalized] {
			seen[normalized] = true
			sentences = append(sentences, normalized)
		}
	}
	for _, source := range sources {
		texts := []string{source.Excerpt}
		if capture := source.FullerEvidence; capture != nil && capture.HasText() {
			texts = append(texts, capture.Text)
		}
		for _, text := range texts {
			for _, sentence := range strings.FieldsFunc(text, func(r rune) bool { return r == '.' || r == '!' || r == '?' || r == '\n' || r == '\r' }) {
				add(sentence)
			}
		}
	}
	return sentences
}

type explanationEvidence struct{ characters, capturedSources int }

func (e explanationEvidence) thin() bool {
	return e.capturedSources == 0 && e.characters < limits.ThinEvidenceCharacters
}

func (e explanationEvidence) rich() bool {
	return e.capturedSources >= limits.RichCapturedSources || e.characters >= limits.RichEvidenceCharacters
}

func evidenceProfile(sources []domain.Article) explanationEvidence {
	var evidence explanationEvidence
	for _, sentence := range uniqueEvidenceSentences(sources) {
		evidence.characters += utf8.RuneCountInString(sentence)
	}
	seen := map[string]bool{}
	for _, source := range sources {
		if capture := source.FullerEvidence; capture != nil && capture.HasText() && strings.TrimSpace(capture.Text) != "" {
			identity := source.ID
			if identity == "" {
				identity = strings.ToLower(strings.TrimSpace(source.Publisher))
			}
			if identity == "" {
				identity = reportingTextIdentity(source)
			}
			if !seen[identity] {
				evidence.capturedSources++
				seen[identity] = true
			}
		}
	}
	return evidence
}

func reviewExplanation() string {
	return explanationCoverage
}

func stationExplanationFingerprint(base string, channel domain.Channel) string {
	if channel.Brief == "" && channel.WritingInstructions == "" {
		return base
	}
	return domain.Hash(base, "station-explanation-v1", channel.Brief, channel.WritingInstructions)
}

func judgmentExplanationFingerprint(base string, judgment *domain.StoryJudgment) string {
	if judgment == nil || !judgment.Fit || judgment.Weight == "skip" {
		return base
	}
	return domain.Hash(base, "weight-length-v1", judgment.Weight)
}
