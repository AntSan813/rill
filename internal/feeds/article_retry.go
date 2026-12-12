package feeds

import (
	"context"
	"sync"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

// ArticleRetryStore keeps admission separate from connector-specific evidence.
// A dispatched outcome is saved before releasing its process-local reservation,
// even when the subsequent report import is superseded or canceled.
type ArticleRetryStore interface {
	FullerEvidenceRetryStates(context.Context, domain.Source, []domain.Article) (map[string]ArticleRetryState, error)
	SaveFullerEvidenceRetry(context.Context, domain.Source, domain.Article) error
}

type articleRetryKey struct {
	owner, url string
}

type articleRetryReservation struct {
	done chan struct{}
	err  error
}

var articleRetries = struct {
	sync.Mutex
	active map[articleRetryKey]*articleRetryReservation
}{active: map[articleRetryKey]*articleRetryReservation{}}

// Refresh and preparation run in one process. Only active reservations live in
// memory; completed retry decisions remain in the store, without a DB lease.
func reserveArticleRetry(ctx context.Context, source domain.Source, report domain.Article) (func(error), error) {
	canonical, err := domain.CanonicalURL(report.CaptureURL())
	if err != nil {
		return nil, err
	}
	key := articleRetryKey{source.OwnerID, canonical}
	for {
		articleRetries.Lock()
		pending := articleRetries.active[key]
		if pending == nil {
			pending = &articleRetryReservation{done: make(chan struct{})}
			articleRetries.active[key] = pending
			articleRetries.Unlock()
			return func(err error) {
				articleRetries.Lock()
				pending.err = err
				delete(articleRetries.active, key)
				close(pending.done)
				articleRetries.Unlock()
			}, nil
		}
		articleRetries.Unlock()
		select {
		case <-pending.done:
			// A failed save cannot authorize a waiter from the old due state.
			if pending.err != nil {
				return nil, errArticleRetryState
			}
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// ArticleRetryState is URL-scoped admission history, separate from a source's
// observed capture. Reading or reusing it does not record a capture attempt.
type ArticleRetryState struct {
	AttemptCount       int
	NextAttemptAt      time.Time
	PermanentRechecked bool
	PermanentFailure   bool
	Terminal           bool
}

func (state ArticleRetryState) due(now time.Time) bool {
	return !state.Terminal && (state.NextAttemptAt.IsZero() || !now.Before(state.NextAttemptAt))
}
