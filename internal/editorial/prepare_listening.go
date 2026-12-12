package editorial

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

var ErrListeningSelectionChanged = errors.New("the selected station coverage changed")

type ListeningPrepared struct {
	Candidate ListeningCandidate `json:"candidate"`
	Show      domain.Show        `json:"show"`
	Segment   domain.Segment     `json:"segment"`
}

type preparedPublicationStore interface {
	PublishPrepared(context.Context, domain.Show, []domain.Segment, int, string, bool) error
}

// PrepareListening pins one still-eligible coverage, sharing the producer's
// existing mutex/cache/write path. It does not personalize the shared playout.
// The mutex ends at return, before any audio render or shared-job wait.
func (p *Producer) PrepareListening(ctx context.Context, expected string, actor string, admin bool) (ListeningPrepared, error) {
	return p.prepareListening(ctx, expected, actor, admin, 0, nil)
}

// PrepareListeningAtVersion rejects replaced settings before missing work
// begins, including when another preparation held the producer mutex. Grouping
// shares this boundary so evidence is acquired before a new target is frozen.
func (p *Producer) PrepareListeningAtVersion(ctx context.Context, expected string, actor string, admin bool, settingsVersion int, started ...func(context.Context) error) (ListeningPrepared, error) {
	var onStart func(context.Context) error
	if len(started) > 0 {
		onStart = started[0]
	}
	return p.prepareListening(ctx, expected, actor, admin, settingsVersion, onStart)
}

func (p *Producer) prepareListening(ctx context.Context, expected string, actor string, admin bool, settingsVersion int, started func(context.Context) error) (_ ListeningPrepared, returnedErr error) {
	ctx = p.PinModels(ctx)
	ctx, err := p.PinDeveloperSettings(ctx)
	if err != nil {
		return ListeningPrepared{}, err
	}
	if usage.IsBackground(ctx) {
		if !p.mu.TryLock() {
			return ListeningPrepared{}, usage.Denied("generation_busy")
		}
	} else {
		p.mu.Lock()
	}
	defer p.mu.Unlock()
	if shared, ok := p.Store.(interface {
		ProductionLock(context.Context, string) (context.Context, func(error), error)
	}); ok {
		var finish func(error)
		ctx, finish, err = shared.ProductionLock(ctx, p.SnapshotChannel().ID)
		if err != nil {
			return ListeningPrepared{}, err
		}
		defer func() { finish(returnedErr) }()
	}
	var result ListeningPrepared
	channel := p.SnapshotChannel()
	if settingsVersion != 0 && channel.SettingsVersion != settingsVersion {
		return result, ErrChannelChanged
	}
	// Audit a started legacy intent after the writer's nonblocking claim, and
	// before acquisition or provider work. Busy writers create no false start.
	if started != nil {
		if err := started(ctx); err != nil {
			return result, err
		}
	}
	now := time.Now().UTC()
	if p.Now != nil {
		now = p.Now().UTC()
	}
	choices, _, _, err := p.candidates(ctx, channel, now)
	if err != nil {
		return result, err
	}
	captured := false
	if settingsVersion != 0 {
		for _, choice := range choices {
			coverage, err := p.coverageForChoice(ctx, channel, choice)
			if err != nil || coverage.CoverageID != expected || choice.frame != nil || choice.publication != nil {
				continue
			}
			ready, err := p.requestedPublicationReady(ctx, channel, choice, actor)
			if err != nil {
				return result, err
			}
			if ready {
				break
			}
			grouped, err := p.assessStoryline(ctx, channel, choice.story.ID, actor, admin, func(story domain.Story) bool {
				captured = true
				return p.captureStoryEvidence(ctx, channel, story)
			})
			if err != nil {
				return result, err
			}
			if grouped {
				return result, ErrListeningSelectionChanged
			}
			break
		}
	}
	if captured || p.captureChoiceEvidence(ctx, channel, choices, expected, actor) {
		choices, _, _, err = p.candidates(ctx, channel, now)
		if err != nil {
			return result, err
		}
	}
	if p.judgeChoices(ctx, channel, choices, expected, actor, admin, now) {
		choices, _, _, err = p.candidates(ctx, channel, now)
		if err != nil {
			return result, err
		}
	}
	var chosen *selected
	var coverage domain.StationCoverage
	for _, choice := range choices {
		if choice.publication != nil && !domain.CanReadPublication(channel, *choice.publication, actor, admin) {
			continue
		}
		value, err := p.coverageForChoice(ctx, channel, choice)
		if err != nil {
			return result, err
		}
		if value.CoverageID == expected {
			copy := choice
			chosen, coverage = &copy, value
			break
		}
	}
	if chosen == nil {
		return result, ErrListeningSelectionChanged
	}
	writer, ok := p.Store.(preparedPublicationStore)
	if !ok {
		return result, fmt.Errorf("station store does not support exact preparation")
	}
	choice := *chosen
	if choice.frame != nil {
		return p.prepareFrame(ctx, channel, *choice.frame, expected, actor, admin, now)
	}
	var segment domain.Segment
	var created bool
	reusable, err := p.reusableListeningChoice(ctx, channel, choice)
	if err != nil {
		return result, err
	}
	if reusable {
		segment = *choice.previous
		if reader, ok := p.Store.(coverageReader); ok {
			coverage, err = reader.StationCoverage(ctx, channel.ID, segment.ID)
			if err != nil {
				return result, err
			}
		}
	} else {
		segment, created, err = p.prepareChoice(ctx, channel, choice, now, p.dialogueFingerprintContext(ctx, channel))
		if err != nil {
			return result, err
		}
		if !created {
			if reader, ok := p.Store.(coverageReader); ok {
				mapped, err := reader.StationCoverage(ctx, channel.ID, segment.ID)
				if err == nil {
					coverage = mapped
				} else if !errors.Is(err, store.ErrNotFound) {
					return result, err
				}
			}
		}
	}
	if coverage.CoverageID != expected {
		return result, ErrListeningSelectionChanged
	}
	coverage.SegmentID = segment.ID
	if coverage.PublicationID == "" {
		coverage.PublicationID = domain.AutomaticPublicationID(channel.ID, segment.ID)
	}
	if coverage.AssociatedAt.IsZero() {
		coverage.AssociatedAt = now
	}
	coverage.GlobalDevelopment = segment.Development()
	cast := segment.Hosts
	if len(cast) == 0 {
		cast = channel.Hosts
	}
	explanation := choice.selection
	show := domain.Show{ID: domain.Hash("listening-show-v1", channel.ID, coverage.PublicationID), ChannelID: channel.ID, Hosts: cast, CreatedAt: now, Writer: segment.Writer, ProducerFingerprint: p.fingerprintContext(ctx, channel), Items: []domain.ShowItem{{Coverage: &coverage, Position: 0, SegmentID: segment.ID, StoryID: segment.StoryID, Title: segment.Title, Mode: choice.mode, Breaking: choice.breaking, Selection: &explanation, BridgeAfter: []domain.Turn{}}}}
	if existing, err := p.Store.Show(ctx, show.ID); err == nil {
		show = existing
	} else if !errors.Is(err, store.ErrNotFound) {
		return result, err
	}
	var segments []domain.Segment
	if created {
		segments = []domain.Segment{segment}
	}
	p.channelMu.RLock()
	defer p.channelMu.RUnlock()
	if channel.SettingsVersion != p.Channel.SettingsVersion || p.fingerprintContext(ctx, channel) != p.fingerprintContext(ctx, p.Channel) {
		return result, ErrChannelChanged
	}
	if err := writer.PublishPrepared(ctx, show, segments, channel.SettingsVersion, actor, admin); err != nil {
		return result, err
	}
	result, err = ListeningPreparedFromSnapshot(show, segment, choice.story)
	result.Candidate = ListeningCandidateAt(result.Candidate, now)
	return result, err
}

func (p *Producer) captureChoiceEvidence(ctx context.Context, channel domain.Channel, choices []selected, expected, actor string) bool {
	if p.Articles == nil || channel.ManualPublication() || channel.AgentSessionStation() {
		return false
	}
	for _, choice := range choices {
		// Approved storylines already freeze their report revisions; acquiring
		// new live text cannot replace that immutable preparation evidence.
		if choice.frame != nil || choice.publication != nil {
			continue
		}
		coverage, err := p.coverageForChoice(ctx, channel, choice)
		if err != nil || coverage.CoverageID != expected {
			continue
		}
		ready, err := p.requestedPublicationReady(ctx, channel, choice, actor)
		if err != nil || ready {
			return false
		}
		return p.captureStoryEvidence(ctx, channel, choice.story)
	}
	return false
}

func (p *Producer) captureStoryEvidence(ctx context.Context, channel domain.Channel, story domain.Story) bool {
	if p.Articles == nil {
		return false
	}
	db, ok := p.Store.(interface {
		FullerEvidenceCandidates(context.Context, domain.Channel, domain.Story, time.Time) ([]feeds.ArticleCaptureRequest, error)
		SaveFullerEvidence(context.Context, feeds.ArticleCaptureRequest) error
	})
	if !ok {
		return false
	}
	// Before a frame is approved these are still ordinary scoped reports.
	story.Origin, story.ChannelID = "", ""
	now := time.Now().UTC()
	if p.Now != nil {
		now = p.Now().UTC()
	}
	requests, err := db.FullerEvidenceCandidates(ctx, channel, story, now)
	if err != nil {
		return false
	}
	p.Articles.CaptureMissing(ctx, requests, db.SaveFullerEvidence)
	// Reread even at the deadline: a capture may have committed just as
	// acquisition finished, and the store owns the resulting evidence.
	return len(requests) > 0
}

// ListeningPreparedFromSnapshot reads the exact job result without consulting
// current ranking, settings or later arrivals. Candidate age is projected at
// show creation; API responses project it again at the request clock. No I/O.
func ListeningPreparedFromSnapshot(show domain.Show, segment domain.Segment, story domain.Story) (ListeningPrepared, error) {
	var result ListeningPrepared
	if len(show.Items) != 1 || show.Items[0].Coverage == nil || show.Items[0].SegmentID != segment.ID {
		return result, store.ErrCompletionInvalid
	}
	item := show.Items[0]
	coverage := *item.Coverage
	if coverage.StationID != show.ChannelID || coverage.SegmentID != segment.ID || coverage.CoverageID != coverage.Coverage.ID() {
		return result, store.ErrCompletionInvalid
	}
	origin := segment.Origin
	if origin == "" {
		origin = domain.OriginReported
	}
	selection := domain.Selection{}
	if item.Selection != nil {
		selection = *item.Selection
	}
	result.Show, result.Segment = show, segment
	result.Candidate = ListeningCandidateAt(ListeningCandidate{PublicationID: coverage.PublicationID, SegmentID: segment.ID, Coverage: coverage.Coverage, CoverageID: coverage.CoverageID, CoverageProvenance: coverage.Provenance, StoryID: segment.StoryID, Title: segment.Title, Origin: origin, Mode: item.Mode, Breaking: item.Breaking, FirstEligibleAt: coverage.FirstEligibleAt, ScriptReady: true, Selection: selection, Story: story}, show.CreatedAt)
	return result, nil
}

// prepareChoice retains the existing scoped cache, source checks and review
// boundary for explicit finite-listening preparation.
func (p *Producer) prepareChoice(ctx context.Context, channel domain.Channel, choice selected, now time.Time, dialogueFingerprint string) (domain.Segment, bool, error) {
	if p.Models != nil {
		// Keep unchanged immutable conversations when only models changed.
		reusable, err := p.reusableProductionChoice(ctx, channel, choice)
		if err != nil {
			return domain.Segment{}, false, err
		}
		if reusable {
			return *choice.previous, false, nil
		}
	}
	var err error
	p.observe(domain.PipelineEvent{At: now, Kind: "story_selected", StoryID: choice.story.ID, Message: choice.mode + ": " + strings.Join(choice.selection.Reasons, "; ")})
	var memories []domain.Memory
	var frozenBrief *providers.Brief
	frozen, readErr := frozenDialogueSpec(ctx)
	if readErr != nil {
		return domain.Segment{}, false, readErr
	} else if frozen != nil {
		raw, err := p.workflowPublicationInput(ctx, channel, *frozen)
		if err != nil {
			return domain.Segment{}, false, err
		}
		var saved providers.Brief
		if json.Unmarshal(raw, &saved) != nil || saved.Story.ID != choice.story.ID {
			return domain.Segment{}, false, ErrListeningSelectionChanged
		}
		allowed, scopeErr := p.scopeStories(ctx, channel, []domain.Story{saved.Story})
		if scopeErr != nil {
			return domain.Segment{}, false, scopeErr
		}
		if len(allowed) != 1 || evidenceFingerprint(allowed[0].Sources) != evidenceFingerprint(saved.Story.Sources) {
			return domain.Segment{}, false, ErrListeningSelectionChanged
		}
		frozenBrief, memories = &saved, saved.Memories
		// The paid dialogue still belongs to this evidence, even if reporting
		// changed before its first publication. Never seed the newer cache.
		choice.evidenceKey = evidenceFingerprint(saved.Story.Sources)
	} else if channel.AgentSessionStation() {
		memories = []domain.Memory{}
	} else if choice.mode == "recap" && choice.replayEvidence {
		memories = choice.previous.Memories
	} else {
		corpus, readErr := p.Store.Stories(ctx)
		if readErr != nil {
			return domain.Segment{}, false, readErr
		}
		corpus, err = p.scopeStories(ctx, channel, corpus)
		if err != nil {
			return domain.Segment{}, false, err
		}
		memories, err = p.Memory.Recall(ctx, providers.MemoryQuery{Story: choice.story, At: now, Limit: 2, Corpus: corpus})
		if err != nil {
			return domain.Segment{}, false, fmt.Errorf("recall related stories: %w", err)
		}
	}
	memories, err = p.scopeMemories(ctx, channel, memories)
	if err != nil {
		return domain.Segment{}, false, err
	}
	if frozenBrief != nil && (len(memories) != len(frozenBrief.Memories) || len(memories) > 0 && domain.JSONHash(memories) != domain.JSONHash(frozenBrief.Memories)) {
		return domain.Segment{}, false, ErrListeningSelectionChanged
	}
	// All memory implementations honor the same temporal and provenance contract.
	valid := []domain.Memory{}
	for _, memory := range memories {
		if memory.StoryID != choice.story.ID && !memory.AsOf.After(now) && len(memory.Sources) > 0 {
			safe := true
			for _, source := range memory.Sources {
				if source.ID == "" || source.PublishedAt.After(now) {
					safe = false
				}
			}
			if safe {
				valid = append(valid, memory)
			}
		}
		if len(valid) == 2 {
			break
		}
	}
	draftMode := choice.mode
	if draftMode == "recap" {
		draftMode = "new"
	}
	briefChannel := channel
	briefChannel.OwnerID, briefChannel.Visibility = "", ""
	briefChannel.CreatedAt, briefChannel.UpdatedAt = time.Time{}, time.Time{}
	brief := providers.Brief{Channel: briefChannel, Story: choice.story, Judgment: choice.selection.Judgment, Mode: draftMode, Previous: choice.previous, Memories: valid}
	bounded := boundedWritingBrief(brief)
	brief.MaxWords = planStory(planInput{Channel: brief.Channel, Sources: bounded.Story.Sources, Judgment: brief.Judgment, DeveloperShort: p.LengthFingerprint(ctx) == developerShortFingerprint}).MaxWords
	if frozenBrief != nil {
		brief = *frozenBrief
	}
	if draftMode != "update" {
		brief.Previous = nil
	} else if brief.Previous != nil {
		allowed := map[string]bool{}
		for _, source := range choice.story.Sources {
			allowed[source.ID] = true
		}
		for _, memory := range valid {
			for _, source := range memory.Sources {
				allowed[source.ID] = true
			}
		}
		for _, source := range brief.Previous.Sources {
			if !allowed[source.ID] {
				// A past conversation can include sources/context which the
				// station no longer permits in a new editorial brief.
				brief.Previous = nil
				break
			}
		}
		if brief.Previous != nil {
			priorSources := append([]domain.Article{}, brief.Previous.Sources...)
			for _, memory := range brief.Previous.Memories {
				priorSources = append(priorSources, memory.Sources...)
			}
			usable, scopeErr := p.fullerSourcesUsable(ctx, channel, priorSources)
			if scopeErr != nil {
				return domain.Segment{}, false, scopeErr
			}
			if !usable {
				brief.Previous = nil
			}
		}
	}
	// Replays keep the same substantive conversation. Coverage labels belong
	// to the queue item, not to a second 'nothing changed' dialogue.
	// All stations, including implicit legacy selections, use scoped evidence.
	// Removing a connector cannot reuse a conversation containing its reports.
	dialogueFingerprint = judgmentExplanationFingerprint(dialogueFingerprint, brief.Judgment)
	key := domain.Hash("station-segment-v1", choice.story.ID, choice.evidenceKey, dialogueFingerprint, domain.JSONHash(valid))
	key = frozenWritingCacheKey(key, frozen)
	segment, err := p.Store.CachedSegment(ctx, key)
	if errors.Is(err, store.ErrNotFound) && choice.mode == "recap" && choice.replayEvidence && choice.previous.EvidenceFingerprint == "" && domain.JSONHash(valid) == domain.JSONHash(choice.previous.Memories) {
		// Adopting explicit source selection can keep a compatible legacy
		// conversation when all its story/context evidence is still allowed.
		legacyKey := domain.Hash("segment-v3", choice.story.ID, fmt.Sprint(choice.previous.Development()), dialogueFingerprint, domain.JSONHash(valid))
		segment, err = p.Store.CachedSegment(ctx, legacyKey)
	}
	if errors.Is(err, store.ErrNotFound) {
		segment, err = p.write(usage.WithScope(ctx, channel.ID, choice.story.ID, ""), brief, key, now)
		if err != nil {
			return domain.Segment{}, false, err
		}
		segment.EvidenceFingerprint = choice.evidenceKey
		// Retain paid work privately before another story or publication fails.
		if err = p.Store.CacheReviewedSegment(ctx, segment); err != nil {
			return domain.Segment{}, false, err
		}
		return segment, true, nil
	} else if err != nil {
		return domain.Segment{}, false, err
	} else {
		p.observe(domain.PipelineEvent{At: now, Kind: "segment_cached", StoryID: choice.story.ID, SegmentID: segment.ID, Message: "Existing immutable conversation reused"})
	}
	// A private cached script still needs atomic publication and coverage.
	_, err = p.Store.Segment(ctx, segment.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return domain.Segment{}, false, err
	}
	return segment, errors.Is(err, store.ErrNotFound), nil
}
