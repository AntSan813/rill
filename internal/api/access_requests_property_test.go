package api_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/api"
	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/store"
)

const accessLedgerTime = "2006-01-02T15:04:05.000000000Z07:00"

type accessProbeMail struct {
	mu       sync.Mutex
	messages []auth.DeliveryMessage
	occupant chan struct{}
}

func (m *accessProbeMail) Send(ctx context.Context, message auth.DeliveryMessage) error {
	if message.To == "occupant@example.test" && m.occupant != nil {
		close(m.occupant)
		<-ctx.Done()
		return ctx.Err()
	}
	m.mu.Lock()
	m.messages = append(m.messages, message)
	m.mu.Unlock()
	return nil
}

func (m *accessProbeMail) count(address, kind string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	count := 0
	for _, message := range m.messages {
		if message.Kind == kind && (message.To == address || message.Kind == auth.AccessRequestNotice && message.Email == address) {
			count++
		}
	}
	return count
}

func waitAccessProbe(t *testing.T, ready func() bool) {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for !ready() {
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatal("fixture delivery did not finish")
		}
	}
}

// One property covers every shared cap. Only the target's private state varies;
// the controlled submissions and everything observable about the probe do not.
func TestAccessRequestEveryCapProbeIsIndependentOfTargetState(t *testing.T) {
	states := []string{"unknown", "pending", "pending_in_cooldown", "invited", "active_account", "suspended_account", "dismissed", "expired_invitation"}
	for _, cap := range []struct {
		name   string
		limit  int
		seedAt time.Time
	}{
		{"daily_storage", 200, now.Add(-2 * time.Hour)},
		{"hourly_receipts", auth.AccessSubmissionHourly, now.Add(-time.Minute)},
		{"worker_capacity", 2, now},
		{"admin_notice", auth.AccessNoticeHourly, now.Add(-time.Minute)},
	} {
		t.Run(cap.name, func(t *testing.T) {
			t.Parallel()
			type observation struct {
				Stored, ReceiptRecorded, RowIDValid, AddressMatches bool
				Status, First, Last, DecidedBy, InvitationID        string
				Decided                                             bool
				Receipts, Notices, ResponseStatus                   int
				ResponseBody                                        string
				ResponseHeaders                                     http.Header
				LedgerDay, LedgerHour, LedgerProbe, LedgerTarget    int
			}
			var observationsMu sync.Mutex
			observations := map[string]observation{}
			t.Cleanup(func() {
				baseline, ok := observations["unknown"]
				if !ok {
					return // The unknown fixture already failed.
				}
				for _, state := range states[1:] {
					if result, ok := observations[state]; ok && !reflect.DeepEqual(result, baseline) {
						t.Errorf("%s: probe differs from unknown target: got %+v; want %+v", state, result, baseline)
					}
				}
			})
			// Run the eight isolated databases concurrently without consuming a
			// testing parallel slot per lease; the four cap groups remain bounded
			// by testing's normal parallel limit.
			var cases sync.WaitGroup
			for _, state := range states {
				cases.Add(1)
				go func() {
					defer cases.Done()
					t.Run(state, func(t *testing.T) {
						ctx := context.Background()
						path := filepath.Join(t.TempDir(), "probe.sqlite")
						repository, err := store.Open(path)
						if err != nil {
							t.Fatal(err)
						}
						t.Cleanup(func() { repository.Close() })
						db, err := sql.Open("sqlite3", path+"?_busy_timeout=5000")
						if err != nil {
							t.Fatal(err)
						}
						t.Cleanup(func() { db.Close() })
						exec := func(query string, args ...any) {
							t.Helper()
							if _, err := db.Exec(query, args...); err != nil {
								t.Fatal("fixture SQL failed", err)
							}
						}
						count := func(query string, args ...any) int {
							t.Helper()
							var result int
							if err := db.QueryRow(query, args...).Scan(&result); err != nil {
								t.Fatal("fixture count failed", err)
							}
							return result
						}
						service, err := auth.New(repository, secureOrigin)
						if err != nil {
							t.Fatal(err)
						}
						t.Cleanup(service.Close)
						service.Now = func() time.Time { return now }
						mail := &accessProbeMail{}
						service.Delivery = mail
						server := &api.Server{Store: repository, Auth: service}
						handler := server.Handler()
						admin := auth.Account{Principal: auth.Principal{AccountID: "admin", ListenerID: "admin", Handle: "admin", Role: "admin"}, Email: "administrator@example.test", Active: true, CreatedAt: now}
						if err := repository.CreateAccount(ctx, admin); err != nil {
							t.Fatal(err)
						}
						const target, probe = "target@example.test", "probe@example.test"
						previous := now.Add(-25 * time.Hour).Format(accessLedgerTime)
						switch state {
						case "pending", "pending_in_cooldown", "dismissed":
							status := "pending"
							if state == "dismissed" {
								status = "dismissed"
							}
							exec("INSERT INTO access_requests(id,email,status,first_requested_at,last_requested_at) VALUES('previous-target',?,?,?,?)", target, status, previous, previous)
							if state == "pending_in_cooldown" {
								if id, err := repository.ReserveAccessRequestMail(ctx, "receipt", auth.HashSecret(target), now.Add(-2*time.Hour)); err != nil || id == 0 {
									t.Fatal("could not seed cooldown", err)
								}
							}
						case "active_account", "suspended_account", "invited", "expired_invitation":
							status := "pending"
							if state == "active_account" {
								status = "active"
							} else if state == "suspended_account" {
								status = "suspended"
							}
							account := auth.Account{Principal: auth.Principal{AccountID: "target", ListenerID: "target", Handle: "target", Role: "listener"}, Email: target, Status: status, Active: status == "active", CreatedAt: now}
							if err := repository.CreateAccount(ctx, account); err != nil {
								t.Fatal(err)
							}
							if state == "invited" || state == "expired_invitation" {
								expires := now.Add(time.Hour)
								if state == "expired_invitation" {
									expires = now
								}
								exec("INSERT INTO account_invitations(id,account_id,token_hash,tier,duration_days,created_at,expires_at,revision) VALUES('target-invite','target','fixture-token','studio',30,?,?,1)", previous, expires.Format(accessLedgerTime))
							}
						}
						if cap.name == "worker_capacity" {
							mail.occupant = make(chan struct{})
							accessRequest(t, handler, "occupant@example.test")
							select {
							case <-mail.occupant:
							case <-time.After(5 * time.Second):
								t.Fatal("could not occupy max-minus-one workers")
							}
						} else {
							// Seed identical controlled request and ledger histories, without
							// spending worker leases or the HTTP peer's admission allowance.
							for i := range cap.limit - 1 {
								address := fmt.Sprintf("controlled-%d@example.test", i)
								at := cap.seedAt.Format(accessLedgerTime)
								exec("INSERT INTO access_requests(id,email,status,first_requested_at,last_requested_at) VALUES(?,?,'pending',?,?)", fmt.Sprint("controlled-", i), address, at, at)
								exec("INSERT INTO access_request_deliveries(category,address_hash,attempted_at) VALUES('submission',?,?)", auth.HashSecret(address), at)
								if cap.name == "hourly_receipts" {
									exec("INSERT INTO access_request_deliveries(category,address_hash,attempted_at,sent_at) VALUES('receipt',?,?,?)", auth.HashSecret(address), at, at)
								}
								if cap.name == "admin_notice" {
									exec("INSERT INTO access_request_deliveries(category,address_hash,attempted_at) VALUES('admin_notice',?,?)", auth.HashSecret(admin.Email), at)
								}
							}
						}
						if got := count("SELECT count(*) FROM access_request_deliveries WHERE category='submission'"); got != cap.limit-1 {
							t.Fatalf("seed ledger = %d, want %d", got, cap.limit-1)
						}
						accessRequest(t, handler, target)
						switch state {
						case "unknown", "pending", "dismissed", "expired_invitation":
							waitAccessProbe(t, func() bool { return mail.count(target, auth.AccessRequestReceipt) == 1 })
						case "active_account":
							waitAccessProbe(t, func() bool { return mail.count(target, auth.AccessAlreadyGranted) == 1 })
						}
						if state == "unknown" || state == "dismissed" || state == "expired_invitation" {
							waitAccessProbe(t, func() bool { return mail.count(target, auth.AccessRequestNotice) == 1 })
						}
						// Let an immediately completed/skipped target finish its mail
						// decision; it must retain its fixed worker lease afterwards.
						time.Sleep(25 * time.Millisecond)
						response := accessRequest(t, handler, probe)
						result := observation{ResponseStatus: response.Code, ResponseBody: response.Body.String(), ResponseHeaders: response.Header().Clone()}
						result.ResponseHeaders.Del("X-Request-ID")
						result.Stored = count("SELECT count(*) FROM access_requests WHERE email=?", probe) != 0
						result.LedgerDay = count("SELECT count(*) FROM access_request_deliveries WHERE category='submission' AND attempted_at>?", now.Add(-24*time.Hour).Format(accessLedgerTime))
						result.LedgerHour = count("SELECT count(*) FROM access_request_deliveries WHERE category='submission' AND attempted_at>?", now.Add(-time.Hour).Format(accessLedgerTime))
						result.LedgerProbe = count("SELECT count(*) FROM access_request_deliveries WHERE category='submission' AND address_hash=?", auth.HashSecret(probe))
						result.LedgerTarget = count("SELECT count(*) FROM access_request_deliveries WHERE category='submission' AND address_hash=?", auth.HashSecret(target))
						if result.Stored && cap.name != "worker_capacity" && result.LedgerHour <= auth.AccessSubmissionHourly {
							waitAccessProbe(t, func() bool {
								return count("SELECT count(*) FROM access_requests WHERE email=? AND receipt_sent_at IS NOT NULL", probe) == 1
							})
						}
						// Observe the complete fixed 10-second leases before canceling.
						// Closing early could hide wrongly admitted mail by canceling a
						// worker before it runs. Cases run concurrently to bound test time.
						time.Sleep(10*time.Second + 100*time.Millisecond)
						service.Close()
						if result.Stored {
							var id, address string
							if err := db.QueryRow("SELECT id,email,status,first_requested_at,last_requested_at,receipt_sent_at IS NOT NULL,decided_at IS NOT NULL,decided_by,invitation_id FROM access_requests WHERE email=?", probe).Scan(&id, &address, &result.Status, &result.First, &result.Last, &result.ReceiptRecorded, &result.Decided, &result.DecidedBy, &result.InvitationID); err != nil {
								t.Fatal("could not observe probe row", err)
							}
							result.RowIDValid = strings.HasPrefix(id, "request-") && len(id) == len("request-")+32
							result.AddressMatches = address == probe
						}
						result.Receipts = mail.count(probe, auth.AccessRequestReceipt)
						result.Notices = mail.count(probe, auth.AccessRequestNotice)
						if result.Stored != (cap.name != "daily_storage") || result.Receipts != 0 || result.Notices != 0 || result.ResponseStatus != http.StatusAccepted {
							t.Errorf("probe escaped the exhausted cap: stored=%t receipts=%d notices=%d status=%d", result.Stored, result.Receipts, result.Notices, result.ResponseStatus)
						}
						observationsMu.Lock()
						observations[state] = result
						observationsMu.Unlock()
						if result.LedgerDay != cap.limit+1 || result.LedgerProbe != 1 || result.LedgerTarget != 1 {
							t.Errorf("admitted submissions missing from ledger: day=%d probe=%d target=%d, want day=%d probe=1 target=1", result.LedgerDay, result.LedgerProbe, result.LedgerTarget, cap.limit+1)
						}
					})
				}()
			}
			cases.Wait()
		})
	}
}
