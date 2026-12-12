package auth

import (
	"context"
	"errors"
	"testing"
	"time"
)

type reportNoticeRepository struct {
	Repository
	reserved map[string]bool
	sent     int
	err      error
}

func (r *reportNoticeRepository) ReserveReportNotice(ctx context.Context, id string, _ time.Time) (ReportNoticeReservation, error) {
	if r.err != nil {
		return ReportNoticeReservation{}, r.err
	}
	if err := ctx.Err(); err != nil {
		return ReportNoticeReservation{}, err
	}
	if r.reserved[id] {
		return ReportNoticeReservation{}, nil
	}
	r.reserved[id] = true
	return ReportNoticeReservation{To: "administrator@example.test", ReportsNotEmailed: 17, SuppressedThrough: 42}, nil
}

func (r *reportNoticeRepository) ReportNoticeSent(_ context.Context, _ string, through int64, _ time.Time) error {
	if through != 42 {
		return errors.New("wrong suppression acknowledgement")
	}
	r.sent++
	return nil
}

func TestReportNoticeReservesBeforeSendAndNeverRetriesFailures(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(map[bool]string{false: "sent", true: "failed"}[failed], func(t *testing.T) {
			repo := &reportNoticeRepository{reserved: map[string]bool{}}
			calls := 0
			service := &Service{Repository: repo, Origin: "https://radio.example"}
			service.Delivery = accessDeliveryFunc(func(ctx context.Context, value DeliveryMessage) error {
				calls++
				if !repo.reserved["report-1"] {
					t.Fatal("delivery preceded reservation")
				}
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) > accessRequestJobWindow {
					t.Fatal("delivery lacked existing bounded job window")
				}
				if value.Kind != AdminReportNotice || value.To != "administrator@example.test" || value.ReportKind != "problem" || value.ReportCategory != "audio" || value.StationID != "station-1" || value.Link != "https://radio.example/admin/reports/report-1" || value.Email != "" || value.ReportsNotEmailed != 17 {
					t.Fatalf("unexpected mail envelope: %+v", value)
				}
				if failed {
					return errors.New("private SMTP error")
				}
				return nil
			})
			for range 2 {
				service.NotifyReport(context.Background(), "report-1", "problem", "audio", "station-1")
			}
			service.reportNoticeWork.Wait()
			t.Cleanup(service.Close)
			wantSent := 1
			if failed {
				wantSent = 0
			}
			if calls != 1 || repo.sent != wantSent {
				t.Fatal("duplicate attempt or wrong success marker", calls, repo.sent)
			}
		})
	}
}

func TestReportNoticeUnavailableAndCanceledAreNonfatal(t *testing.T) {
	var absent *Service
	absent.NotifyReport(context.Background(), "report", "idea", "", "")
	repo := &reportNoticeRepository{reserved: map[string]bool{}}
	service := &Service{Repository: repo}
	service.NotifyReport(context.Background(), "report", "idea", "", "")
	if len(repo.reserved) != 0 {
		t.Fatal("disabled delivery reserved a notice")
	}
	service.Delivery = accessDeliveryFunc(func(context.Context, DeliveryMessage) error {
		t.Fatal("unavailable or canceled reservation sent mail")
		return nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	service.NotifyReport(ctx, "canceled", "idea", "", "")
	repo.err = errors.New("database unavailable")
	service.NotifyReport(context.Background(), "failed", "idea", "", "")
}

func TestReportNoticeDeliveryDoesNotBlockAndSurvivesRequestCompletion(t *testing.T) {
	repo := &reportNoticeRepository{reserved: map[string]bool{}}
	service := &Service{Repository: repo, Origin: "https://radio.example"}
	started, returned, release := make(chan context.Context, 1), make(chan struct{}), make(chan struct{})
	defer service.Close()
	defer close(release)
	service.Delivery = accessDeliveryFunc(func(ctx context.Context, _ DeliveryMessage) error {
		started <- ctx
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	request, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		service.NotifyReport(request, "report", "idea", "", "")
		close(returned)
	}()
	var delivery context.Context
	select {
	case delivery = <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("delivery did not start")
	}
	select {
	case <-returned:
	case <-time.After(5 * time.Second):
		t.Fatal("submission waited for SMTP")
	}
	cancel()
	if err := delivery.Err(); err != nil {
		t.Fatal("request completion canceled committed notice", err)
	}
}

func TestReportNoticeShutdownCancelsDelivery(t *testing.T) {
	repo := &reportNoticeRepository{reserved: map[string]bool{}}
	service := &Service{Repository: repo, Origin: "https://radio.example"}
	started := make(chan struct{})
	service.Delivery = accessDeliveryFunc(func(ctx context.Context, _ DeliveryMessage) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	})
	service.NotifyReport(context.Background(), "report", "idea", "", "")
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("delivery did not start")
	}
	service.Close()
	if repo.sent != 0 {
		t.Fatal("canceled notice acknowledged its suppression summary")
	}
	service.NotifyReport(context.Background(), "report", "idea", "", "")
}
