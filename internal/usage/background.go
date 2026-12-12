package usage

import (
	"context"
	"sync/atomic"
)

type backgroundKey struct{}
type backgroundWork struct {
	foreground atomic.Bool
	promotion  context.Context
	promote    context.CancelFunc
}

// WithBackground keeps optional preparation behind listener work across the
// writer, review and speech scopes of one shared job.
func WithBackground(ctx context.Context) context.Context {
	promotion, promote := context.WithCancel(context.Background())
	return context.WithValue(ctx, backgroundKey{}, &backgroundWork{promotion: promotion, promote: promote})
}

func IsBackground(ctx context.Context) bool {
	value, _ := ctx.Value(backgroundKey{}).(*backgroundWork)
	return value != nil && !value.foreground.Load()
}

// PromoteBackground retains a shared job once a listener explicitly requests
// its exact result. Later optional-work cancellation cannot revoke that intent.
func PromoteBackground(ctx context.Context) {
	if value, ok := ctx.Value(backgroundKey{}).(*backgroundWork); ok {
		value.foreground.Store(true)
		value.promote()
	}
}

// OnForeground lets an existing transport queue update the promoted job's
// priority without canceling or duplicating its admitted work.
func OnForeground(ctx context.Context, changed func()) func() bool {
	if value, ok := ctx.Value(backgroundKey{}).(*backgroundWork); ok {
		return context.AfterFunc(value.promotion, changed)
	}
	return func() bool { return false }
}
