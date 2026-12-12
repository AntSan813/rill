package analytics_test

import (
	"database/sql"
	"fmt"
	"testing"

	"github.com/AntSan813/rill/internal/analytics"
	_ "github.com/mattn/go-sqlite3"
)

func TestCohortSQLMatchesCohort(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	query := "SELECT " + analytics.CohortSQL("account_id", "test_traffic", "listener_id", "owner_id") +
		" FROM (SELECT ? AS account_id, ? AS test_traffic, ? AS listener_id, ? AS owner_id)"
	for _, account := range []string{"", "account"} {
		for _, test := range []int{0, 1} {
			for _, owner := range []string{"", "system", "owner"} {
				for _, equal := range []bool{false, true} {
					listener := "other-listener"
					if equal {
						listener = owner
					}
					t.Run(fmt.Sprintf("account=%q/test=%d/owner=%q/equal=%t", account, test, owner, equal), func(t *testing.T) {
						var got string
						if err := db.QueryRow(query, account, test, listener, owner).Scan(&got); err != nil {
							t.Fatal(err)
						}
						if want := analytics.Cohort(account, test != 0, listener, owner); got != want {
							t.Fatalf("SQL cohort = %q; analytics.Cohort = %q", got, want)
						}
					})
				}
			}
		}
	}
}
