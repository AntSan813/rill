package store

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/insights"
)

func TestInsightPublicationFirstPlayUsesSelectiveIndex(t *testing.T) {
	db, q := seedInsightPipeline(t)
	ctx := context.Background()
	r, err := db.insightReader(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"publication_played", "publication_unheard", "time_to_first_play"} {
		for _, opt := range []insightSQLOptions{{}, {Records: true}, {By: "station"}, {By: "source"}} {
			t.Run(fmt.Sprintf("%s/%s/records=%t", id, opt.By, opt.Records), func(t *testing.T) {
				m, _ := insights.Lookup(id)
				source, err := r.sql(ctx, m, q, opt)
				if err != nil {
					t.Fatal(err)
				}
				rows, err := db.db.QueryContext(ctx, "EXPLAIN QUERY PLAN "+source.Query, source.Args...)
				if err != nil {
					t.Fatal(err)
				}
				defer rows.Close()
				var plan []string
				selective := false
				for rows.Next() {
					var node, parent, unused int
					var detail string
					if err := rows.Scan(&node, &parent, &unused, &detail); err != nil {
						t.Fatal(err)
					}
					plan = append(plan, detail)
					if strings.HasPrefix(detail, "SEARCH audible ") || strings.HasPrefix(detail, "SCAN audible") {
						if strings.Contains(detail, "USING INDEX listener_plays_segment (segment_id=?)") {
							selective = true
						} else {
							t.Errorf("first-play lookup must search the exact segment, not station history: %s", detail)
						}
					}
				}
				if err := rows.Err(); err != nil {
					t.Fatal(err)
				}
				if !selective {
					t.Fatalf("first-play lookup has no selective segment index search: %s", strings.Join(plan, "; "))
				}
			})
		}
	}
}
