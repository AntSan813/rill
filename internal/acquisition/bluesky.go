package acquisition

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
)

// Bluesky follows one permanent account identity through the shared feed client.
type Bluesky struct {
	Client feeds.Client
}

func (bluesky Bluesky) Fetch(ctx context.Context, source domain.Source, now time.Time) (feeds.FetchResult, error) {
	did, ok := domain.BlueskyDID(source.URL)
	if !ok {
		return feeds.FetchResult{}, errors.New("invalid_configuration")
	}
	body, err := bluesky.Client.BlueskyAuthorFeed(ctx, did)
	if err != nil {
		return feeds.FetchResult{}, err
	}
	return feeds.BlueskyReports(body, source, now, bluesky.Client.MaxItems)
}

func (bluesky Bluesky) Inspect(ctx context.Context, draft domain.Source, now time.Time) (Discovery, error) {
	actor, explicit := feeds.BlueskyActor(draft.URL)
	if !explicit {
		return Discovery{}, feeds.ErrBlueskyInvalidQuery
	}
	body, err := bluesky.Client.BlueskyProfileOf(ctx, actor)
	if err != nil {
		return Discovery{}, err
	}
	profile, err := feeds.BlueskyProfile(body)
	if err != nil {
		return Discovery{}, err
	}
	source := domain.Source{
		Kind: "bluesky", Access: "public", URL: domain.BlueskyProfileURL(profile.DID),
		Name: blueskyName(profile), Bluesky: &domain.BlueskyConfig{Handle: profile.Handle},
	}
	body, err = bluesky.Client.BlueskyAuthorFeed(ctx, profile.DID)
	if err != nil {
		return Discovery{}, err
	}
	result, err := feeds.BlueskyReports(body, source, now, feeds.PreviewItemLimit)
	if err != nil {
		return Discovery{}, err
	}
	items := make([]feeds.PreviewItem, 0, len(result.Reports))
	for _, report := range result.Reports {
		items = append(items, feeds.PreviewItem{
			Title: report.Title, Summary: report.Excerpt, SummaryWords: len(strings.Fields(report.Excerpt)),
			URL: report.URL, LinkedURL: report.LinkedURL, PublishedAt: report.PublishedAt,
		})
	}
	return Discovery{Source: source, Items: items, Alternatives: []Alternative{}}, nil
}

func (bluesky Bluesky) Preview(ctx context.Context, source domain.Source, now time.Time) ([]feeds.PreviewItem, error) {
	result, err := bluesky.Inspect(ctx, source, now)
	return result.Items, err
}

func (bluesky Bluesky) Search(ctx context.Context, query string) ([]Candidate, error) {
	query = strings.TrimSpace(query)
	if err := feeds.ValidateBlueskyQuery(query); err != nil {
		return nil, err
	}
	if actor, explicit := feeds.BlueskyActor(query); explicit {
		body, err := bluesky.Client.BlueskyProfileOf(ctx, actor)
		if err == nil {
			profile, err := feeds.BlueskyProfile(body)
			if err != nil {
				return nil, err
			}
			return []Candidate{blueskyCandidate(profile)}, nil
		}
		if !errors.Is(err, feeds.ErrBlueskyAccountNotFound) {
			return nil, err
		}
	}
	body, err := bluesky.Client.BlueskySearch(ctx, query)
	if err != nil {
		return nil, err
	}
	profiles, err := feeds.BlueskyCandidates(body)
	if err != nil {
		return nil, err
	}
	candidates := make([]Candidate, 0, min(len(profiles), feeds.BlueskySearchLimit))
	for _, profile := range profiles[:min(len(profiles), feeds.BlueskySearchLimit)] {
		candidates = append(candidates, blueskyCandidate(profile))
	}
	return candidates, nil
}

func blueskyName(profile feeds.BlueskyProfileData) string {
	name := feeds.Clean(profile.DisplayName)
	if name == "" {
		name = profile.Handle
	}
	for len(name) > domain.SourceNameLimit {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	return name
}

func blueskyCandidate(profile feeds.BlueskyProfileData) Candidate {
	description := []rune(feeds.Clean(profile.Description))
	if len(description) > feeds.BlueskyDescriptionRunes {
		description = description[:feeds.BlueskyDescriptionRunes]
	}
	return Candidate{
		Kind: "bluesky", URL: domain.BlueskyProfileURL(profile.DID), Name: blueskyName(profile),
		Handle: profile.Handle, Description: string(description), Verified: profile.Verified, Bot: profile.Bot,
	}
}
