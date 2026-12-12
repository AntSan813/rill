package editorial

import (
	"sort"
	"unicode/utf8"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

const (
	StoryJudgeEvidenceCharacters = 16000
	StoryJudgeReportLimit        = 4
	WritingEvidenceCharacters    = 64000
	writingEvidenceVersion       = "formats-v1"

	writingCurrentCharacters = 32000
	writingPriorCharacters   = 16000
	writingMemoryCharacters  = 8000
	minimumBodyCharacters    = 400
)

// WritingPolicyVersion also separates durable preparation receipts across
// policy rollouts, including seeded stations with no saved curation settings.
const WritingPolicyVersion = writingEvidenceVersion

// CurrentScriptPolicies is ordered by preference for compatible cached scripts.
// Request builders remain selected by the exact frozen writing policy.
func CurrentScriptPolicies() []string { return []string{"formats-v1", "reporting-input-v2"} }

func IsCurrentScriptPolicy(version string) bool {
	for _, policy := range CurrentScriptPolicies() {
		if version == policy {
			return true
		}
	}
	return false
}

func reportingTextIdentity(report domain.Article) string {
	body := ""
	if report.FullerEvidence != nil && report.FullerEvidence.HasText() {
		body = report.FullerEvidence.Text
	}
	return domain.JSONHash(judgeReport{Publisher: normalizedJudgeText(report.Publisher), Title: normalizedJudgeText(report.Title), Excerpt: normalizedJudgeText(report.Excerpt), ArticleText: normalizedJudgeText(body)})
}

func reportingCharacters(report domain.Article) int {
	chars := utf8.RuneCountInString(report.Excerpt)
	if report.FullerEvidence != nil && report.FullerEvidence.HasText() {
		chars += utf8.RuneCountInString(report.FullerEvidence.Text)
	}
	return chars
}

func boundedReportingText(text string, limit int) string {
	if utf8.RuneCountInString(text) <= limit {
		return text
	}
	return string([]rune(text)[:limit])
}

// modelCapture keeps what a model needs to weigh captured text. Provenance
// stays out: fuller_evidence.source_id names the connector, yet it looks
// exactly like the report ids a writer must cite in source_ids.
func modelCapture(capture domain.FullerEvidence) domain.FullerEvidence {
	return domain.FullerEvidence{Status: capture.Status, URL: capture.URL, CheckedAt: capture.CheckedAt, AcquiredAt: capture.AcquiredAt, Text: capture.Text, Truncated: capture.Truncated, FailureCode: capture.FailureCode}
}

func boundedEvidenceReports(reports []domain.Article, reportLimit, textLimit int) []domain.Article {
	type rankedReport struct {
		report               domain.Article
		identity, stableHash string
		characters           int
	}
	ordered := make([]rankedReport, 0, len(reports))
	for _, report := range reports {
		ordered = append(ordered, rankedReport{report, reportingTextIdentity(report), domain.JSONHash(report.StableEvidence()), reportingCharacters(report)})
	}
	sort.Slice(ordered, func(i, j int) bool {
		left, right := ordered[i], ordered[j]
		if !left.report.PublishedAt.Equal(right.report.PublishedAt) {
			return left.report.PublishedAt.After(right.report.PublishedAt)
		}
		if left.characters != right.characters {
			return left.characters > right.characters
		}
		if left.identity != right.identity {
			return left.identity < right.identity
		}
		return left.stableHash < right.stableHash
	})
	seen := map[string]bool{}
	result := []domain.Article{}
	remaining := textLimit
	bodyReserve := 0
	var bodies []int
	for _, ranked := range ordered {
		if seen[ranked.identity] {
			continue
		}
		report := ranked.report
		// The report count reserves room for every selected RSS excerpt, whose
		// persisted contract is at most 4,000 characters.
		report.Excerpt = boundedReportingText(report.Excerpt, textLimit/reportLimit)
		excerptCharacters := utf8.RuneCountInString(report.Excerpt)
		reserve := 0
		if report.FullerEvidence != nil && report.FullerEvidence.HasText() {
			reserve = min(minimumBodyCharacters, utf8.RuneCountInString(report.FullerEvidence.Text))
		}
		// Long feed excerpts must not crowd acquired detail out of every
		// report. Prefer fewer reports with both kinds of evidence intact.
		if excerptCharacters+bodyReserve+reserve > remaining {
			continue
		}
		seen[ranked.identity] = true
		bodyReserve += reserve
		remaining -= excerptCharacters
		if report.FullerEvidence != nil {
			capture := modelCapture(*report.FullerEvidence)
			report.FullerEvidence = &capture
			if capture.HasText() && capture.Text != "" {
				bodies = append(bodies, len(result))
			} else {
				capture.Text = ""
			}
		}
		result = append(result, report)
		if len(result) == reportLimit {
			break
		}
	}
	// Short bodies release their unused share before longer ones are clipped;
	// one large article cannot crowd out the other selected reports.
	sort.SliceStable(bodies, func(i, j int) bool {
		return utf8.RuneCountInString(result[bodies[i]].FullerEvidence.Text) < utf8.RuneCountInString(result[bodies[j]].FullerEvidence.Text)
	})
	for i, index := range bodies {
		capture := result[index].FullerEvidence
		body := boundedReportingText(capture.Text, remaining/(len(bodies)-i))
		if body != capture.Text {
			capture.Text, capture.Truncated = body, true
		}
		remaining -= utf8.RuneCountInString(body)
	}
	return result
}

func boundedWritingBrief(brief providers.Brief) providers.Brief {
	brief.Story.Sources = boundedEvidenceReports(brief.Story.Sources, 8, writingCurrentCharacters)
	if brief.Previous != nil {
		previous := *brief.Previous
		previous.Sources = boundedEvidenceReports(previous.Sources, 2, writingPriorCharacters)
		// Previous sources already include that publication's related reporting;
		// serializing its memories again would bypass the input budget.
		previous.Memories, previous.ReportingSources = nil, nil
		brief.Previous = &previous
	}
	brief.Memories = append([]domain.Memory(nil), brief.Memories[:min(2, len(brief.Memories))]...)
	for i := range brief.Memories {
		brief.Memories[i].Sources = boundedEvidenceReports(brief.Memories[i].Sources, 1, writingMemoryCharacters)
	}
	return brief
}

func boundedFrameWritingInput(input frameWritingInput) frameWritingInput {
	input.Target.Story.Sources = boundedEvidenceReports(input.Target.Story.Sources, 8, writingCurrentCharacters)
	input.History = append([]domain.FrameTarget(nil), input.History...)
	if len(input.History) != 0 {
		budget := (WritingEvidenceCharacters - writingCurrentCharacters) / len(input.History)
		for i := range input.History {
			input.History[i].Story.Sources = boundedEvidenceReports(input.History[i].Story.Sources, max(1, budget/8000), budget)
		}
	}
	return input
}
