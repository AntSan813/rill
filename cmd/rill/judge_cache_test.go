package main

import (
	"context"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
)

func TestStartupStoryJudgeCacheIncludesPinnedEffort(t *testing.T) {
	producer := &editorial.Producer{}
	configureStoryJudge(producer)
	identity := func(effort, additional string) string {
		ctx := providers.WithSnapshot(context.Background(), providers.Snapshot{
			Text:                   providers.Preview{},
			Efforts:                map[domain.AIRole]string{domain.RoleJudge: effort},
			AdditionalInstructions: map[domain.AIRole]string{domain.RoleJudge: additional},
		})
		if producer.JudgeTextProvider(ctx) != producer.JudgeProvider(ctx) {
			t.Fatal("startup judge did not select the pinned judge provider")
		}
		return producer.JudgePromptIdentity(ctx)
	}
	for _, additional := range []string{"", "Prefer reported research."} {
		legacy := domain.Hash(string(domain.RoleJudge), additional)
		if identity("", additional) != legacy || identity("default", additional) != legacy {
			t.Fatal("default effort discarded the historical judge cache identity")
		}
		low, high := identity("low", additional), identity("high", additional)
		if low == legacy || high == legacy || low == high {
			t.Fatal("startup judge reused a judgment made with different effort")
		}
	}
}
