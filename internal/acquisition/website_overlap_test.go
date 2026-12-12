package acquisition

import (
	"context"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
)

func TestWebsiteIsHarmlessToRSSOnlyRegistry(t *testing.T) {
	// The previous binary registers only RSS and reads Source JSON without the
	// optional Website field. Dispatch must fail before attempting any network.
	registry := Registry{"rss": RSS{}}
	_, err := registry.Fetch(context.Background(), domain.Source{Kind: "website", URL: "https://site.example/news"}, time.Time{})
	if err == nil || err.Error() != `connector "website" is not installed` {
		t.Fatal("RSS-only binary did not retain the safe missing-connector error", err)
	}
}
