package editorial_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
)

type overlapWriter struct {
	calls   atomic.Int32
	started chan struct{}
	finish  chan struct{}
}

func (*overlapWriter) Info() providers.Info { return providers.Preview{}.Info() }
func (w *overlapWriter) GenerateJSON(ctx context.Context, request providers.JSONRequest) (json.RawMessage, error) {
	if request.Task == "dialogue" {
		w.calls.Add(1)
		w.started <- struct{}{}
		select {
		case <-w.finish:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return providers.Preview{}.GenerateJSON(ctx, request)
}

func TestTwoProcessProducersShareOneScriptBeforePublication(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shared.sqlite")
	a, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	ctx := context.Background()
	channel, err := a.EnsureChannel(ctx, domain.DefaultChannel())
	if err != nil {
		t.Fatal(err)
	}
	importAll(t, a, source("shared-script", "Atlas releases a language model"))
	writer := &overlapWriter{started: make(chan struct{}, 4), finish: make(chan struct{})}
	producer := func(db *store.Store) *editorial.Producer {
		return &editorial.Producer{Store: db, Text: writer, Memory: editorial.LocalMemory{Reader: db}, Channel: channel, Now: func() time.Time { return now }}
	}
	blue, green := producer(a), producer(b)
	pool, err := blue.ListeningPool(ctx, "listener", false, now)
	if err != nil || len(pool) != 1 {
		t.Fatal("missing preparation", pool, err)
	}
	type result struct {
		value editorial.ListeningPrepared
		err   error
	}
	results := make(chan result, 2)
	go func() {
		value, err := blue.PrepareListening(ctx, pool[0].CoverageID, "listener", false)
		results <- result{value, err}
	}()
	select {
	case <-writer.started:
	case <-time.After(3 * time.Second):
		t.Fatal("first writer did not start")
	}
	go func() {
		value, err := green.PrepareListening(ctx, pool[0].CoverageID, "listener", false)
		results <- result{value, err}
	}()
	select {
	case <-writer.started:
		close(writer.finish)
		<-results
		<-results
		t.Fatal("second process purchased an identical script")
	case <-time.After(150 * time.Millisecond):
	}
	close(writer.finish)
	var first string
	for range 2 {
		select {
		case result := <-results:
			if result.err != nil {
				t.Fatal(result.err)
			}
			if first == "" {
				first = result.value.Segment.ID
			}
			if result.value.Segment.ID != first {
				t.Fatal("processes published different scripts")
			}
		case <-time.After(3 * time.Second):
			t.Fatal("shared script did not complete")
		}
	}
	if writer.calls.Load() != 1 {
		t.Fatalf("paid writer attempts=%d", writer.calls.Load())
	}
}
