package editorial

import (
	"context"
	"errors"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
)

type ExcludedCounts struct {
	Judged         int `json:"judged"`
	TooOld         int `json:"too_old"`
	OutsideTopics  int `json:"outside_topics"`
	OutsideSources int `json:"outside_sources"`
	FutureDated    int `json:"future_dated"`
}
type PreviewItem struct {
	StoryID   string           `json:"story_id"`
	Title     string           `json:"title"`
	Mode      string           `json:"mode"`
	Breaking  bool             `json:"breaking"`
	Selection domain.Selection `json:"selection"`
}
type Preview struct {
	Judgments       []JudgedPreviewItem     `json:"judgments"`
	At              time.Time               `json:"at"`
	SettingsVersion int                     `json:"settings_version"`
	Policy          domain.CurationSettings `json:"curation"`
	TotalStories    int                     `json:"total_stories"`
	EligibleStories int                     `json:"eligible_stories"`
	Excluded        ExcludedCounts          `json:"excluded"`
	Publishers      []string                `json:"publishers"`
	Items           []PreviewItem           `json:"items"`
}

type JudgedPreviewItem struct {
	StoryID  string               `json:"story_id"`
	Title    string               `json:"title"`
	Excluded bool                 `json:"excluded"`
	Judgment domain.StoryJudgment `json:"judgment"`
}

func sourceBoost(story domain.Story, policy domain.CurationSettings) float64 {
	weights := map[string]float64{}
	for _, source := range policy.Sources {
		weights[strings.ToLower(strings.TrimSpace(source.Publisher))] = source.Weight
	}
	publishers := storyPublishers(story)
	if len(publishers) == 0 {
		return 0
	}
	boost := 0.0
	for publisher := range publishers {
		if weight, ok := weights[publisher]; ok {
			boost += (weight - 1) * 1.5
		}
	}
	return boost / float64(len(publishers))
}

func selectionTotal(score domain.SelectionScore) float64 {
	return score.Importance + score.Relevance + score.Freshness + score.Coverage + score.Mode + score.SourcePreference - score.DiversityPenalty
}

func selectionFreshness(age float64, breaking bool) float64 {
	points := domain.FreshPoints * math.Exp(-age/domain.FreshTau.Hours())
	if breaking && age >= 0 && age < domain.FreshWindow.Hours() {
		points += domain.BreakingPoints
	}
	return points
}

func selectionExcludes(story domain.Story, brief domain.ProducerBrief, judgment *domain.StoryJudgment) bool {
	return judgeExcludes(story, judgment) || !story.HasEditorialOverride() && judgment != nil && domain.KindTreatment(brief, judgment.Kind) == "skip"
}

func selectionFor(story domain.Story, channel domain.Channel, mode string, age float64, breaking bool) domain.Selection {
	matched := []string{}
	wanted := normalizedValues(channel.Labels)
	for _, label := range domain.Unique(story.Labels) {
		if wanted[strings.ToLower(strings.TrimSpace(label))] {
			matched = append(matched, strings.TrimSpace(label))
		}
	}
	sort.Strings(matched)
	publishers := []string{}
	seen := storyPublishers(story)
	for _, source := range story.Sources {
		key := strings.ToLower(strings.TrimSpace(source.Publisher))
		if seen[key] {
			delete(seen, key)
			publishers = append(publishers, source.Publisher)
		}
	}
	sort.Strings(publishers)
	importance := domain.UnjudgedPoints
	if story.HasEditorialOverride() {
		importance = story.Importance * domain.TreatmentPoints("deep")
	}
	score := domain.SelectionScore{Importance: importance, Relevance: labelRelevance(story.Labels, channel.Labels) * 0.5, Freshness: selectionFreshness(age, breaking), Coverage: domain.ReachPoints * float64(min(max(len(publishers)-1, 0), domain.ReachCap)), SourcePreference: sourceBoost(story, channel.CurationSettings())}
	reasons := []string{}
	if breaking {
		reasons = append(reasons, "Fresh breaking reporting adds airtime priority")
	}
	switch mode {
	case "new":
		score.Mode = 2
		reasons = append(reasons, "First coverage on this station")
	case "update":
		score.Mode = 3
		reasons = append(reasons, "Reporting changed since the station's last segment")
	case "recap":
		score.Mode = -3
		reasons = append(reasons, "Unchanged reporting; reuse the substantive conversation")
	}
	reasons = append(reasons, "Matches "+strings.Join(matched, ", "))
	if score.SourcePreference > 0 {
		reasons = append(reasons, "Preferred publishers add airtime priority")
	}
	if score.SourcePreference < 0 {
		reasons = append(reasons, "Publisher preferences reduce airtime priority")
	}
	score.Total = selectionTotal(score)
	return domain.Selection{MatchedTopics: matched, Publishers: publishers, AgeHours: age, Reasons: reasons, Score: score}
}

// Production and inspection use exactly the same eligibility and scoring path.
func (p *Producer) candidates(ctx context.Context, channel domain.Channel, now time.Time) ([]selected, ExcludedCounts, []domain.Story, error) {
	window := preparationStoryWindow{}
	if readinessWindow(ctx) {
		// A newly approved frame may cite older member reports. Its fresh
		// target bounds those members before their individual history reads.
		window.publishedAfter = now.Add(-domain.FreshWindow)
		window.includeIDs = map[string]bool{}
		if db, ok := p.Store.(storylineStore); ok && !channel.ManualPublication() && !channel.AgentSessionStation() {
			targets, err := db.FrameTargets(ctx, channel.ID)
			if err != nil {
				return nil, ExcludedCounts{}, nil, err
			}
			for _, target := range targets {
				age := now.Sub(target.FirstEligibleAt)
				if target.FirstEligibleAt.IsZero() || age < 0 || age >= domain.FreshWindow {
					continue
				}
				for _, member := range target.Frame.Members {
					window.includeIDs[member.StoryID] = true
				}
			}
		}
	}
	return p.candidatesMatching(ctx, channel, now, window)
}

// Bounds select a coarse corpus before decoding stored JSON or reading story
// history. Shared eligibility still checks scoped clocks and exact coverage.
type preparationStoryWindow struct {
	firstSeenSince time.Time
	publishedAfter time.Time
	includeIDs     map[string]bool
}

func (window preparationStoryWindow) includes(story domain.Story, now time.Time) bool {
	if !window.firstSeenSince.IsZero() && (story.FirstSeen.Before(window.firstSeenSince) || story.FirstSeen.After(now)) {
		return false
	}
	return window.publishedAfter.IsZero() || story.LatestPublishedAt.After(window.publishedAfter) || window.includeIDs[story.ID]
}

func (p *Producer) candidatesMatching(ctx context.Context, channel domain.Channel, now time.Time, window preparationStoryWindow) ([]selected, ExcludedCounts, []domain.Story, error) {
	if channel.ManualPublication() {
		// Authored publications have no story-judge approval. Publishing a
		// script alone must not opt it into automatic speech preparation.
		if readinessWindow(ctx) {
			return []selected{}, ExcludedCounts{}, nil, nil
		}
		return p.creatorCandidates(ctx, channel, now)
	}
	var all []domain.Story
	var err error
	if reader, ok := p.Store.(interface {
		PreparationStories(context.Context, time.Time, time.Time, []string) ([]domain.Story, error)
	}); ok && (!window.firstSeenSince.IsZero() || !window.publishedAfter.IsZero()) {
		ids := make([]string, 0, len(window.includeIDs))
		for id := range window.includeIDs {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		all, err = reader.PreparationStories(ctx, window.firstSeenSince, window.publishedAfter, ids)
	} else {
		all, err = p.Store.Stories(ctx)
	}
	if err != nil {
		return nil, ExcludedCounts{}, nil, err
	}
	visible := []domain.Story{}
	for _, story := range all {
		if domain.ReportingUsableForChannel(story, channel) && window.includes(story, now) {
			visible = append(visible, story)
		}
	}
	all = visible
	policy := channel.CurationSettings()
	ranked := []selected{}
	excluded := ExcludedCounts{}
	scoped, err := p.scopeStories(ctx, channel, all)
	if err != nil {
		return nil, excluded, nil, err
	}
	excluded.OutsideSources = len(all) - len(scoped)
	for _, story := range scoped {
		if story.LatestPublishedAt.After(now) {
			excluded.FutureDated++
			continue
		}
		age := now.Sub(story.LatestPublishedAt).Hours()
		if age > float64(policy.MaxAgeHours) {
			excluded.TooOld++
			continue
		}
		if !matchesChannelTopics(story, channel) {
			excluded.OutsideTopics++
			continue
		}
		mode := "new"
		evidenceKey := evidenceFingerprint(story.Sources)
		replayEvidence := false
		var previous *domain.Segment
		last, err := p.Store.LastPublishedSegment(ctx, story.ID, channel.ID)
		if err == nil {
			previous = &last
			mode = "recap"
			development, compatible := scopedDevelopment(story, last)
			if compatible {
				compatible, err = p.fullerSnapshotsUsable(ctx, channel, story, last)
				if err != nil {
					return nil, excluded, nil, err
				}
			}
			replayEvidence = compatible
			if development {
				mode = "update"
			} else if replayEvidence && last.EvidenceFingerprint != "" {
				evidenceKey = last.EvidenceFingerprint
			}
		} else if !errors.Is(err, store.ErrNotFound) {
			return nil, excluded, nil, err
		}
		choice := selected{story: story, mode: mode, previous: previous, evidenceKey: evidenceKey, replayEvidence: replayEvidence}
		coverage, err := p.coverageForChoice(ctx, channel, choice)
		if err != nil {
			return nil, excluded, nil, err
		}
		// Shared scoring uses immutable coverage age; the eligibility cutoff
		// above continues to use the latest report's publication time.
		age = now.Sub(coverage.FirstEligibleAt).Hours()
		choice.breaking = story.Breaking && mode != "recap" && age < domain.FreshWindow.Hours()
		choice.selection = selectionFor(story, channel, mode, age, choice.breaking)
		choice.score = choice.selection.Score.Total
		ranked = append(ranked, choice)
	}
	ranked, err = p.frameChoices(ctx, channel, ranked, now)
	for _, choice := range ranked {
		if choice.frame != nil {
			all = append(all, choice.story)
		}
	}
	db, provider := p.storyJudge(ctx)
	brief, _ := channel.EffectiveProducerBrief()
	judged := ranked[:0]
	for _, choice := range ranked {
		judgment := p.readStoryJudgment(ctx, db, provider, channel, p.judgeStorySnapshot(ctx, choice.story))
		kindSkipped := judgment != nil && domain.KindTreatment(brief, judgment.Kind) == "skip"
		if selectionExcludes(choice.story, brief, judgment) || readinessWindow(ctx) && choice.frame == nil && (judgment == nil || !judgment.Fit || judgment.Weight == "skip" || kindSkipped) {
			excluded.Judged++
			continue
		}
		choice.selection.Judgment = judgment
		if judgment != nil {
			if !choice.story.HasEditorialOverride() {
				choice.selection.Score.Importance = domain.TreatmentPoints(domain.KindTreatment(brief, judgment.Kind))
			}
			choice.selection.Score.Total = selectionTotal(choice.selection.Score)
			choice.score = choice.selection.Score.Total
		}
		judged = append(judged, choice)
	}
	ranked = judged
	return ranked, excluded, all, err
}

// EligibleStories is the read-only library counterpart of producer selection.
func (p *Producer) EligibleStories(ctx context.Context) ([]domain.Story, error) {
	now := time.Now().UTC()
	if p.Now != nil {
		now = p.Now().UTC()
	}
	choices, _, _, err := p.candidates(ctx, p.SnapshotChannel(), now)
	if err != nil {
		return nil, err
	}
	values := []domain.Story{}
	for _, choice := range choices {
		values = append(values, choice.story)
	}
	return values, nil
}

// Preview is read-only: it never asks hosts to write, recalls memory or publishes.
func (p *Producer) Preview(ctx context.Context) (Preview, error) {
	channel := p.SnapshotChannel()
	policy := channel.CurationSettings()
	now := time.Now().UTC()
	if p.Now != nil {
		now = p.Now().UTC()
	}
	candidates, excluded, all, err := p.candidates(ctx, channel, now)
	if err != nil {
		return Preview{}, err
	}
	result := Preview{At: now, SettingsVersion: channel.SettingsVersion, Policy: policy, TotalStories: len(all), EligibleStories: len(candidates), Excluded: excluded, Publishers: []string{}, Items: []PreviewItem{}, Judgments: []JudgedPreviewItem{}}
	scoped, err := p.scopeStories(ctx, channel, all)
	if err != nil {
		return Preview{}, err
	}
	for _, story := range all {
		if story.Origin == domain.OriginFrame {
			scoped = append(scoped, story)
		}
	}
	db, provider := p.storyJudge(ctx)
	brief, _ := channel.EffectiveProducerBrief()
	for _, story := range scoped {
		// Use only the same scoped snapshots used by selection, never a global
		// summary that may include a deselected or another owner's source.
		if judgment := p.readStoryJudgment(ctx, db, provider, channel, p.judgeStorySnapshot(ctx, story)); judgment != nil {
			result.Judgments = append(result.Judgments, JudgedPreviewItem{story.ID, story.Title, selectionExcludes(story, brief, judgment), *judgment})
		}
	}
	for _, story := range all {
		for _, source := range story.Sources {
			result.Publishers = append(result.Publishers, source.Publisher)
		}
	}
	result.Publishers = domain.Unique(result.Publishers)
	sort.Strings(result.Publishers)
	for _, choice := range selectRundown(candidates, policy.StoriesPerShow, policy.Diversity == "balanced") {
		result.Items = append(result.Items, PreviewItem{StoryID: choice.story.ID, Title: choice.story.Title, Mode: choice.mode, Breaking: choice.breaking, Selection: choice.selection})
	}
	return result, nil
}
