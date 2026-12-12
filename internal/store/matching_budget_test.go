package store

import (
	"context"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AntSan813/rill/internal/curation"
	"github.com/AntSan813/rill/internal/domain"
)

type budgetMatcher struct{}

func (budgetMatcher) Match(ctx context.Context, article domain.Article, stories []domain.Story, _ string, _ time.Time) *domain.StoryMatchDecision {
	if len(curation.MatchCandidates(article, stories)) == 0 {
		return nil
	}
	_, cancel := StoryMatchingContext(ctx)
	cancel()
	return nil
}

func TestStoryMatchingBudgetIgnoresImportsWithoutCandidates(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "budget.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := WithStoryMatchingBudget(context.Background())
	if _, err = db.EnsureChannel(ctx, domain.DefaultChannel()); err != nil {
		t.Fatal(err)
	}
	db.SetStoryMatcher(budgetMatcher{}, domain.DefaultChannel().ID)
	at := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	article := domain.Article{URL: "https://fixture.example/first", Publisher: "Fictional", Title: "Fictional Nighthawk launch details", PublishedAt: at}
	if _, err = db.Import(ctx, []domain.Article{article}, at); err != nil {
		t.Fatal(err)
	}
	budget := ctx.Value(matchingBudgetKey{}).(*matchingBudget)
	if budget.used != 0 {
		t.Fatal("feed acquisition consumed matching time with no candidates")
	}
	if _, err = db.Import(ctx, []domain.Article{article}, at); err != nil {
		t.Fatal(err)
	}
	if budget.used != 0 {
		t.Fatal("an unchanged report started optional matching")
	}
	article.URL = "https://fixture.example/second"
	article.Title = "Nighthawk toolkit arrives"
	if _, err = db.Import(ctx, []domain.Article{article}, at); err != nil {
		t.Fatal(err)
	}
	if budget.used == 0 {
		t.Fatal("eligible matching did not start its deadline")
	}
}

func TestStoryMatchingBudgetCountsWorkRatherThanIdleQueueTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := WithStoryMatchingBudget(context.Background())
		work, cancel := StoryMatchingContext(ctx)
		time.Sleep(domain.StoryMatchStartFloor)
		cancel()
		if work.Err() != context.Canceled {
			t.Fatal("matching context did not cancel")
		}
		// The request pacer returns a deferral immediately. The refresh may do
		// other work before another slot opens without consuming this budget.
		time.Sleep(time.Minute)
		work, cancel = StoryMatchingContext(ctx)
		deadline, ok := work.Deadline()
		if !ok || time.Until(deadline) != domain.StoryMatchCallTimeout {
			t.Fatal("idle time consumed the active matching budget", time.Until(deadline))
		}
		time.Sleep(domain.StoryMatchCallTimeout)
		synctest.Wait()
		if work.Err() != context.DeadlineExceeded {
			t.Fatal("active matching exceeded its call timeout", work.Err())
		}
		cancel()
		work, cancel = StoryMatchingContext(ctx)
		defer cancel()
		if work.Err() != context.DeadlineExceeded {
			t.Fatal("exhausted refresh bought another matching call")
		}
	})
}

func TestStoryMatchingStartGateDoesNotCancelAdmittedCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := WithStoryMatchingBudget(context.Background())
		budget := ctx.Value(matchingBudgetKey{}).(*matchingBudget)
		usedBeforeCall := domain.StoryMatchPreflightBudget - domain.StoryMatchStartFloor
		budget.used = usedBeforeCall
		work, stop := StoryMatchingContext(ctx)
		workDuration := domain.StoryMatchCallTimeout - time.Nanosecond
		time.Sleep(workDuration)
		if work.Err() != nil {
			t.Fatal("the active budget canceled a call that passed the start gate", work.Err())
		}
		stop()
		if budget.used != usedBeforeCall+workDuration {
			t.Fatal("completed work was not charged", budget.used)
		}
		work, stop = StoryMatchingContext(ctx)
		defer stop()
		if work.Err() == nil {
			t.Fatal("an exhausted start gate admitted another call")
		}
	})
}

func TestStoryMatchingStartFloorAndPerCallDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := WithStoryMatchingBudget(context.Background())
		budget := ctx.Value(matchingBudgetKey{}).(*matchingBudget)
		budget.used = domain.StoryMatchPreflightBudget - domain.StoryMatchStartFloor
		work, stop := StoryMatchingContext(ctx)
		deadline, ok := work.Deadline()
		if !ok || time.Until(deadline) != domain.StoryMatchCallTimeout {
			stop()
			t.Fatal("eligible call did not receive its full independent deadline", time.Until(deadline))
		}
		time.Sleep(domain.StoryMatchCallTimeout - time.Nanosecond)
		if work.Err() != nil {
			stop()
			t.Fatal("start budget canceled an admitted call before its deadline", work.Err())
		}
		stop()

		// One nanosecond less than the start floor must close the gate.
		budget.used = domain.StoryMatchPreflightBudget - domain.StoryMatchStartFloor + time.Nanosecond
		work, stop = StoryMatchingContext(ctx)
		stop()
		if work.Err() != context.DeadlineExceeded {
			t.Fatal("a call started with less than the minimum start budget")
		}
	})
}

func TestStoryMatchingDeadlineLeavesParentSettlementMargin(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		parentWindow := domain.StoryMatchCallTimeout + domain.StoryMatchSettlementMargin - time.Nanosecond
		parent, cancel := context.WithTimeout(context.Background(), parentWindow)
		defer cancel()
		work, stop := StoryMatchingContext(WithStoryMatchingBudget(parent))
		defer stop()
		deadline, ok := work.Deadline()
		if !ok || time.Until(deadline) != parentWindow-domain.StoryMatchSettlementMargin {
			t.Fatal("matching deadline did not reserve the parent settlement margin", time.Until(deadline))
		}
	})
}
