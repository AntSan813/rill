package feeds

import (
	"context"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

const (
	ArticlePreparationTimeout  = 10 * time.Second
	ArticlePreparationReports  = 4
	ArticlePreparationCooldown = time.Minute
)

type ArticleCaptureRequest struct {
	Source domain.Source
	Report domain.Article
	Retry  *ArticleRetryState
}

func (request ArticleCaptureRequest) NeedsCapture(now time.Time) bool {
	source, report := request.Source, request.Report
	return source.Enabled && source.CapturesArticles() && source.OwnerID == report.AcquisitionScope && source.FullerEvidence != nil && source.FullerEvidence.Enabled &&
		report.CaptureURL() != "" && (report.FullerEvidence == nil || report.FullerEvidence.RetryDue(now)) && (request.Retry == nil || request.Retry.due(now)) && allowedArticleURL(report.CaptureURL(), source.FullerEvidence) == nil
}

type articleAttempt struct {
	done    chan struct{}
	until   time.Time
	success bool
}

type pendingArticleCapture struct {
	request ArticleCaptureRequest
	attempt *articleAttempt
}

// ArticlePreparation shares publisher admission and failed-attempt cooldowns
// between stations without changing scheduled refresh allowances.
type ArticlePreparation struct {
	Client   Client
	mu       sync.Mutex
	attempts map[string]*articleAttempt
}

func (p *ArticlePreparation) reserve(request ArticleCaptureRequest) (*articleAttempt, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.Client.evidenceNow()
	for key, attempt := range p.attempts {
		if !attempt.until.IsZero() && !now.Before(attempt.until) {
			delete(p.attempts, key)
		}
	}
	plain := request.Report.StableEvidence()
	plain.FullerEvidence, plain.Labels = nil, nil
	key := domain.Hash(request.Source.ID, request.Source.FullerEvidencePolicyHash(), domain.JSONHash(plain))
	if attempt := p.attempts[key]; attempt != nil {
		return attempt, false
	}
	if p.attempts == nil {
		p.attempts = map[string]*articleAttempt{}
	}
	attempt := &articleAttempt{done: make(chan struct{})}
	p.attempts[key] = attempt
	return attempt, true
}

func (p *ArticlePreparation) finish(attempt *articleAttempt, success bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	attempt.success = success
	attempt.until = p.Client.evidenceNow().Add(ArticlePreparationCooldown)
	// Persistence must finish before another station reloads the shared report.
	close(attempt.done)
}

// articleAttemptFits reads the clock as well as ctx.Err(): under load the
// deadline's timer can fire late, letting a fetch start after the deadline.
func articleAttemptFits(ctx context.Context) bool {
	deadline, ok := ctx.Deadline()
	return ctx.Err() == nil && (!ok || time.Now().Before(deadline))
}

// CaptureMissing uses the same extraction and provenance path as refresh. Its
// deadline belongs only to acquisition, so an unavailable publisher cannot
// cancel the subsequent judge or writer.
func (p *ArticlePreparation) CaptureMissing(ctx context.Context, requests []ArticleCaptureRequest, save func(context.Context, ArticleCaptureRequest) error) bool {
	ctx, cancel := context.WithTimeout(ctx, ArticlePreparationTimeout)
	defer cancel()
	requests = append([]ArticleCaptureRequest(nil), requests...)
	sort.SliceStable(requests, func(i, j int) bool {
		if requests[i].Report.PublishedAt.Equal(requests[j].Report.PublishedAt) {
			return requests[i].Report.ID < requests[j].Report.ID
		}
		return requests[i].Report.PublishedAt.After(requests[j].Report.PublishedAt)
	})
	groups := map[string][]pendingArticleCapture{}
	seen := map[string]bool{}
	results := make(chan bool, ArticlePreparationReports)
	for _, request := range requests {
		report := request.Report
		if len(seen) >= ArticlePreparationReports {
			break
		}
		if seen[report.ID] || !request.NeedsCapture(p.Client.evidenceNow()) {
			continue
		}
		attempt, started := p.reserve(request)
		seen[report.ID] = true
		if !started {
			go func() {
				select {
				case <-attempt.done:
					results <- attempt.success
				case <-ctx.Done():
					results <- false
				}
			}()
			continue
		}
		parsed, _ := url.Parse(report.CaptureURL())
		host := strings.ToLower(parsed.Hostname())
		groups[host] = append(groups[host], pendingArticleCapture{request, attempt})
	}
	client := p.Client
	limits := client.ArticleLimits
	limits.RefreshTimeout = ArticlePreparationTimeout
	budget := newFullerBudget(limits)
	for _, group := range groups {
		go func() {
			for _, pending := range group {
				request := pending.request
				if !articleAttemptFits(ctx) {
					p.finish(pending.attempt, false)
					results <- false
					continue
				}
				capture := client.captureArticleWithRetry(ctx, request.Source, request.Report, budget, request.Retry)
				request.Report.FullerEvidence = capture
				// Failures must survive process restarts too. A bounded persistence
				// context retains the final timeout without delaying the writer.
				success := false
				if capture.AttemptCount > 0 {
					persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
					err := save(persist, request)
					cancel()
					success = err == nil && capture.Status == "acquired"
				}
				p.finish(pending.attempt, success)
				results <- success
			}
		}()
	}
	changed := false
	for range len(seen) {
		select {
		case success := <-results:
			changed = changed || success
		case <-ctx.Done():
			return changed
		}
	}
	return changed
}
