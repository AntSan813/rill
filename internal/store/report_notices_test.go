package store

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
)

func TestReportNoticeOneCurrentAdministratorAndDurableReservation(t *testing.T) {
	db, _, admin, clock := enrollmentFixture(t)
	ctx := context.Background()
	if err := db.ensureReportNoticeSchema(ctx); err != nil {
		t.Fatal(err)
	}
	if address, err := db.ReserveReportNotice(ctx, "no-admin", *clock); err != nil || address.To != "" {
		t.Fatal("administrator without email received notice", address, err)
	}
	if _, err := db.db.Exec("UPDATE accounts SET email=? WHERE id=?", " Z-admin@Example.com ", admin.AccountID); err != nil {
		t.Fatal(err)
	}
	for _, fixture := range []struct {
		id, email, role string
		active          bool
	}{
		{"earlier-admin", "a-admin@example.com", "admin", true},
		{"inactive", "0-inactive@example.com", "admin", false},
		{"listener", "0-listener@example.com", "listener", true},
		{"invalid", "invalid", "admin", true},
	} {
		account := auth.Account{Principal: auth.Principal{AccountID: fixture.id, ListenerID: fixture.id, Handle: fixture.id, Role: fixture.role}, Email: fixture.email, Active: fixture.active, CreatedAt: *clock}
		if err := db.CreateAccount(ctx, account); err != nil {
			t.Fatal(err)
		}
	}
	report, _, err := db.SubmitListenerReport(ctx, admin.AccountID, admin.ListenerID, true, domain.ListenerReportInput{RequestID: "notice-report", Kind: "idea", ListenerReportData: domain.ListenerReportData{Description: "Notice fixture"}}, *clock)
	if err != nil {
		t.Fatal(err)
	}
	var reservations atomic.Int32
	var work sync.WaitGroup
	for range 12 {
		work.Add(1)
		go func() {
			defer work.Done()
			address, err := db.ReserveReportNotice(ctx, report.ID, *clock)
			if err != nil {
				t.Error(err)
			} else if address.To != "" {
				reservations.Add(1)
				if address.To != "a-admin@example.com" {
					t.Error("wrong eligible mailbox", address)
				}
			}
		}()
	}
	work.Wait()
	if reservations.Load() != 1 {
		t.Fatal("concurrent report notification was duplicated", reservations.Load())
	}
	var hash, attempted string
	var sent sql.NullString
	if err := db.db.QueryRow("SELECT address_hash,attempted_at,sent_at FROM listener_report_deliveries WHERE report_id=?", report.ID).Scan(&hash, &attempted, &sent); err != nil || hash != auth.HashSecret("a-admin@example.com") || sent.Valid {
		t.Fatal("unsent reservation lost hash or state", hash, sent, err)
	}
	at := clock.Add(time.Minute)
	if err := db.ReportNoticeSent(ctx, report.ID, 0, at); err != nil {
		t.Fatal(err)
	}
	if err := db.db.QueryRow("SELECT sent_at FROM listener_report_deliveries WHERE report_id=?", report.ID).Scan(&sent); err != nil || sent.String != at.UTC().Format(sqlTimeLayout) {
		t.Fatal("success marker missing", sent, err)
	}
	if address, err := db.ReserveReportNotice(ctx, report.ID, at); err != nil || address.To != "" {
		t.Fatal("successful notice retried", address, err)
	}
	if err := db.ReportNoticeSent(ctx, "missing", 0, at); err != auth.ErrAccountNotFound {
		t.Fatal("missing reservation marked sent", err)
	}
}

func noticeReport(t *testing.T, db *Store, account auth.Account, request string, at time.Time) domain.ListenerReport {
	t.Helper()
	report, _, err := db.SubmitListenerReport(context.Background(), account.AccountID, account.ListenerID, true, domain.ListenerReportInput{RequestID: request, Kind: "idea", ListenerReportData: domain.ListenerReportData{Description: "Private fixture description"}}, at)
	if err != nil {
		t.Fatal(err)
	}
	return report
}

func reopenNoticeStore(t *testing.T, db *Store) *Store {
	t.Helper()
	var seq int
	var name, path string
	if err := db.db.QueryRow("PRAGMA database_list").Scan(&seq, &name, &path); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reopened.Close() })
	return reopened
}

func TestReportNoticeLimitsAreDurableAcrossConcurrentStores(t *testing.T) {
	db, _, admin, clock := enrollmentFixture(t)
	ctx := context.Background()
	if _, err := db.db.Exec("UPDATE accounts SET email='admin@example.com' WHERE id=?", admin.AccountID); err != nil {
		t.Fatal(err)
	}
	other := reopenNoticeStore(t, db)
	type candidate struct{ id, account string }
	reports := []candidate{}
	for i := range 6 {
		account := auth.Account{Principal: auth.Principal{AccountID: fmt.Sprintf("submitter-%d", i), ListenerID: fmt.Sprintf("listener-%d", i), Handle: fmt.Sprintf("submitter-%d", i), Role: "listener"}, Active: true, CreatedAt: *clock}
		if err := db.CreateAccount(ctx, account); err != nil {
			t.Fatal(err)
		}
		for j := range 8 {
			report := noticeReport(t, db, account, fmt.Sprintf("report-%d-%d", i, j), *clock)
			reports = append(reports, candidate{report.ID, account.AccountID})
		}
	}
	var mu sync.Mutex
	allowed := map[string]int{}
	var work sync.WaitGroup
	for i, report := range reports {
		work.Add(1)
		go func(i int, report candidate) {
			defer work.Done()
			writer := []*Store{db, other}[i%2]
			reservation, err := writer.ReserveReportNotice(ctx, report.id, *clock)
			if err != nil {
				t.Error(err)
			} else if reservation.To != "" {
				mu.Lock()
				allowed[report.account]++
				mu.Unlock()
			}
		}(i, report)
	}
	work.Wait()
	total := 0
	for account, count := range allowed {
		total += count
		if count > auth.AdminReportNoticesPerAccountPerHour {
			t.Errorf("account %s reserved %d notices", account, count)
		}
	}
	if total != auth.AdminReportNoticesPerHour {
		t.Fatal("concurrent global allowance", total)
	}
	// New process handles and recipient changes cannot reset the reservations.
	reopened := reopenNoticeStore(t, db)
	if _, err := db.db.Exec("UPDATE accounts SET email='replacement@example.com' WHERE id=?", admin.AccountID); err != nil {
		t.Fatal(err)
	}
	extra := noticeReport(t, db, admin, "after-reopen", *clock)
	if reservation, err := reopened.ReserveReportNotice(ctx, extra.ID, *clock); err != nil || reservation.To != "" {
		t.Fatal("reopen or recipient rotation reset the global budget", reservation, err)
	}
	var count, suppressed int
	if err := db.db.QueryRow("SELECT COUNT(*),COUNT(CASE WHEN address_hash='' THEN 1 END) FROM listener_report_deliveries").Scan(&count, &suppressed); err != nil || count != 49 || suppressed != 39 {
		t.Fatal("suppressed reports were lost or counted as mail attempts", count, suppressed, err)
	}
	if reservation, err := reopened.ReserveReportNotice(ctx, extra.ID, clock.Add(time.Hour)); err != nil || reservation.To != "" {
		t.Fatal("suppressed report was later emailed individually", reservation, err)
	}
}

func TestReportNoticeSuppressionSummarySurvivesFailureAndExcludesLaterArrivals(t *testing.T) {
	db, _, admin, clock := enrollmentFixture(t)
	ctx := context.Background()
	if _, err := db.db.Exec("UPDATE accounts SET email='admin@example.com' WHERE id=?", admin.AccountID); err != nil {
		t.Fatal(err)
	}
	reserve := func(request string, at time.Time) auth.ReportNoticeReservation {
		t.Helper()
		report := noticeReport(t, db, admin, request, at)
		reservation, err := db.ReserveReportNotice(ctx, report.ID, at)
		if err != nil {
			t.Fatal(err)
		}
		return reservation
	}
	for i := range auth.AdminReportNoticesPerAccountPerHour {
		if reservation := reserve(fmt.Sprintf("first-%d", i), *clock); reservation.To == "" {
			t.Fatal("available account allowance refused", reservation)
		}
	}
	for i := range 2 {
		if reservation := reserve(fmt.Sprintf("suppressed-%d", i), *clock); reservation.To != "" {
			t.Fatal("account allowance exceeded", reservation)
		}
	}
	db = reopenNoticeStore(t, db)
	at := clock.Add(time.Hour)
	// The exact hour boundary releases previous attempts; failed SMTP leaves
	// the suppressed count pending for the next allowed notice.
	for i := range 2 {
		if reservation := reserve(fmt.Sprintf("failed-%d", i), at); reservation.To == "" || reservation.ReportsNotEmailed != 2 {
			t.Fatal("pending summary lost across reopen or send failure", reservation)
		}
	}
	report := noticeReport(t, db, admin, "successful-summary", at)
	summary, err := db.ReserveReportNotice(ctx, report.ID, at)
	if err != nil || summary.To == "" || summary.ReportsNotEmailed != 2 {
		t.Fatal(summary, err)
	}
	if reservation := reserve("during-send", at); reservation.To != "" {
		t.Fatal("failed attempts refunded the account budget", reservation)
	}
	if err := db.ReportNoticeSent(ctx, report.ID, summary.SuppressedThrough, at); err != nil {
		t.Fatal(err)
	}
	at = at.Add(time.Hour)
	report = noticeReport(t, db, admin, "remaining-summary", at)
	summary, err = db.ReserveReportNotice(ctx, report.ID, at)
	if err != nil || summary.To == "" || summary.ReportsNotEmailed != 1 {
		t.Fatal("same-clock suppression during SMTP was acknowledged without being emailed", summary, err)
	}
	if err := db.ReportNoticeSent(ctx, report.ID, summary.SuppressedThrough, at); err != nil {
		t.Fatal(err)
	}
	if reservation := reserve("empty-summary", at); reservation.To == "" || reservation.ReportsNotEmailed != 0 {
		t.Fatal("already delivered summary was counted again", reservation)
	}
}
