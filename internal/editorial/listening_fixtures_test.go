package editorial_test

import (
	"context"
	"errors"
	"fmt"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/store"
)

// Historical manifest fixtures explicitly prepare each story. Production
// editions no longer supply scripts as a side effect of assembling a show.
func prepareTestShow(p *editorial.Producer, ctx context.Context, count int, exclusions ...[]string) (domain.Show, error) {
	channel := p.SnapshotChannel()
	if count == 0 {
		count = channel.CurationSettings().StoriesPerShow
	}
	if count < 1 || count > 15 {
		return domain.Show{}, fmt.Errorf("invalid fixture count")
	}
	preview, err := p.Preview(ctx)
	if err != nil {
		return domain.Show{}, err
	}
	pool, err := p.ListeningPool(ctx, channel.OwnerID, false, p.Now())
	if err != nil {
		return domain.Show{}, err
	}
	if len(exclusions) > 0 {
		excluded := map[string]bool{}
		for _, id := range exclusions[0] {
			excluded[id] = true
		}
		remaining := preview.Items[:0]
		for _, item := range preview.Items {
			if !excluded[item.StoryID] || item.Mode == "update" || item.Breaking {
				remaining = append(remaining, item)
			}
		}
		if len(remaining) > 0 {
			preview.Items = remaining
		}
	}
	show := domain.Show{ChannelID: channel.ID, Hosts: channel.Hosts, CreatedAt: p.Now(), ProducerFingerprint: p.Fingerprint(), Writer: p.Text.Info().Name, Items: []domain.ShowItem{}}
	if tracked, ok := p.Store.(interface {
		PipelineRevision(context.Context) (int64, error)
	}); ok {
		show.PipelineRevision, err = tracked.PipelineRevision(ctx)
		if err != nil {
			return show, err
		}
	}
	var failures []error
	for _, item := range preview.Items[:min(count, len(preview.Items))] {
		for _, candidate := range pool {
			if candidate.StoryID != item.StoryID {
				continue
			}
			prepared, err := p.PrepareListening(ctx, candidate.CoverageID, channel.OwnerID, false)
			if err != nil {
				failures = append(failures, err)
				break
			}
			entry := prepared.Show.Items[0]
			entry.Position, entry.Selection = len(show.Items), &item.Selection
			entry.Mode, entry.Breaking = item.Mode, item.Breaking
			show.Items = append(show.Items, entry)
			break
		}
	}
	if len(show.Items) == 0 {
		return show, errors.Join(append(failures, store.ErrNotFound)...)
	}
	if len(failures) > 0 {
		show.PipelineRevision = 0
	}
	identity := append([]domain.ShowItem{}, show.Items...)
	for i := range identity {
		identity[i].Selection, identity[i].Coverage = nil, nil
	}
	show.ID = domain.Hash("fixture-listening-manifest", show.ProducerFingerprint, domain.JSONHash(identity))
	if existing, err := p.Store.Show(ctx, show.ID); err == nil {
		show = existing
		if err = p.Store.ActivateShow(ctx, show); err != nil {
			return show, err
		}
	} else if err = p.Store.Publish(ctx, show, nil); err != nil {
		return show, err
	}
	return show, errors.Join(failures...)
}
