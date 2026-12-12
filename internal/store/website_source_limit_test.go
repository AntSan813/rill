package store

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

func TestWebsiteSharesOwnedSourceLimitWithRSS(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "sources.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	clock := time.Now().UTC()
	for i := range domain.OwnedSourceLimit {
		kind := "rss"
		if i%2 != 0 {
			kind = "website"
		}
		_, err = db.SaveSource(ctx, domain.Source{Name: fmt.Sprintf("Owned source %d", i), Kind: kind, URL: fmt.Sprintf("https://site.example/news/%d", i), OwnerID: "owner", Access: "public", Enabled: true}, 0, clock)
		if err != nil {
			t.Fatal("source rejected before the shared limit", i, err)
		}
	}
	for _, kind := range []string{"rss", "website"} {
		_, err = db.SaveSource(ctx, domain.Source{Name: "Over limit", Kind: kind, URL: "https://site.example/extra", OwnerID: "owner", Access: "public", Enabled: true}, 0, clock)
		if !errors.Is(err, ErrSourceLimit) {
			t.Fatal("kind bypassed the shared creator limit", kind, err)
		}
	}
}
