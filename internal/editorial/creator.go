package editorial

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
)

type creatorPublicationStore interface {
	StationPublications(context.Context, string) ([]domain.Publication, error)
	Segment(context.Context, string) (domain.Segment, error)
}

func (p *Producer) creatorCandidates(ctx context.Context, channel domain.Channel, now time.Time) ([]selected, ExcludedCounts, []domain.Story, error) {
	reader, ok := p.Store.(creatorPublicationStore)
	if !ok {
		return nil, ExcludedCounts{}, nil, fmt.Errorf("the station store does not support creator publications")
	}
	values, err := reader.StationPublications(ctx, channel.ID)
	if err != nil {
		return nil, ExcludedCounts{}, nil, err
	}
	ranked, all := []selected{}, []domain.Story{}
	excluded := ExcludedCounts{}
	for _, value := range values {
		if !value.SupersededAt.IsZero() || !value.WithdrawnAt.IsZero() {
			continue
		}
		all = append(all, value.StorySnapshot)
		if !domain.PublicationEligible(channel, value, now) {
			if channel.SourceMode == domain.SourcesOriginalOnly && value.Origin != domain.OriginCreator {
				excluded.OutsideSources++
			} else if value.FirstEligibleAt.After(now) {
				excluded.FutureDated++
			} else {
				excluded.TooOld++
			}
			continue
		}
		segment, err := reader.Segment(ctx, value.SegmentID)
		if err != nil {
			return nil, excluded, all, err
		}
		story := value.StorySnapshot
		story.LatestPublishedAt = value.FirstEligibleAt
		story.Breaking = false
		selection := selectionFor(story, channel, "authored", now.Sub(value.FirstEligibleAt).Hours(), false)
		selection.Reasons = []string{"Explicit creator publication", "Publication retains its story age"}
		ranked = append(ranked, selected{story: story, mode: "authored", previous: &segment, publication: &value, score: selection.Score.Total, selection: selection})
	}
	return ranked, excluded, all, nil
}

// produceManual assembles exact published transcripts, never generated drafts,
// memory or audio. It uses the same eligible set as creator inspection.
func (p *Producer) ProduceManual(ctx context.Context, count int, exclude []string, actor string, admin bool) (domain.Show, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.produceManual(ctx, p.SnapshotChannel(), count, exclude, actor, admin)
}

func (p *Producer) produceManual(ctx context.Context, channel domain.Channel, count int, exclude []string, actor string, admin bool) (domain.Show, error) {
	if !channel.ManualPublication() {
		return domain.Show{}, fmt.Errorf("the station uses automatic production")
	}
	policy := channel.CurationSettings()
	if !policy.Valid() {
		return domain.Show{}, fmt.Errorf("invalid station curation settings")
	}
	if count == 0 {
		count = policy.StoriesPerShow
	}
	if count < 1 || count > 15 {
		return domain.Show{}, fmt.Errorf("story count must be between 1 and 15")
	}
	now := time.Now().UTC()
	if p.Now != nil {
		now = p.Now().UTC()
	}
	choices, _, _, err := p.creatorCandidates(ctx, channel, now)
	if err != nil {
		return domain.Show{}, err
	}
	passed := map[string]bool{}
	for _, id := range exclude {
		passed[id] = true
	}
	remaining := []selected{}
	for _, choice := range choices {
		if !passed[choice.story.ID] && domain.CanReadPublication(channel, *choice.publication, actor, admin) {
			remaining = append(remaining, choice)
		}
	}
	choices = remaining
	if len(choices) == 0 {
		return domain.Show{}, fmt.Errorf("no current creator publications are available for this station")
	}
	// Keep current ranking; listener arrivals/heard ordering belongs to the
	// scheduler slice. Inspection and assembly use the same rundown function.
	choices = selectRundown(choices, count, policy.Diversity == "balanced")
	items := []domain.ShowItem{}
	for _, choice := range choices[:min(count, len(choices))] {
		items = append(items, domain.ShowItem{Position: len(items), SegmentID: choice.previous.ID, StoryID: choice.story.ID, Title: choice.previous.Title, Mode: "authored", BridgeAfter: []domain.Turn{}})
	}
	fingerprint := p.fingerprint(channel)
	show := domain.Show{ID: domain.Hash("creator-show-v1", fingerprint, domain.JSONHash(items)), ChannelID: channel.ID, Hosts: channel.Hosts, CreatedAt: now, Writer: "creator", ProducerFingerprint: fingerprint, Items: items}
	p.channelMu.RLock()
	defer p.channelMu.RUnlock()
	if channel.SettingsVersion != p.Channel.SettingsVersion || !p.Channel.ManualPublication() {
		return domain.Show{}, ErrChannelChanged
	}
	existing, err := p.Store.Show(ctx, show.ID)
	if err == nil {
		return existing, p.Store.ActivateShow(ctx, existing)
	}
	if !errors.Is(err, store.ErrNotFound) {
		return show, err
	}
	return show, p.Store.Publish(ctx, show, nil)
}
