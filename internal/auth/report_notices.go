package auth

import (
	"context"
	"net/url"
	"time"
)

const (
	AdminReportNotice = "admin_report_notice"
	// AdminReportNoticesPerHour protects the administrator inbox across all reports.
	AdminReportNoticesPerHour = 10
	// AdminReportNoticesPerAccountPerHour prevents one submitter from dominating notices.
	AdminReportNoticesPerAccountPerHour = 3
)

type ReportNoticeReservation struct {
	To                string
	ReportsNotEmailed int
	SuppressedThrough int64
}

type ReportNoticeRepository interface {
	ReserveReportNotice(context.Context, string, time.Time) (ReportNoticeReservation, error)
	ReportNoticeSent(context.Context, string, int64, time.Time) error
}

// NotifyReport is best-effort after a committed new report. It reserves before
// delivery, retains failed attempts and never exposes user-authored text to the
// mail transport. A duplicate notification call cannot send another message.
// SMTP runs after reservation, outside the submission path; durable hourly
// reservations bound these background jobs without a second admission path.
func (s *Service) NotifyReport(ctx context.Context, reportID, kind, category, stationID string) {
	if s == nil || s.Delivery == nil || ctx.Err() != nil {
		return
	}
	repo, ok := s.Repository.(ReportNoticeRepository)
	if !ok {
		return
	}
	// Reuse the access-notice job budget for the complete reserve/send operation.
	bounded, cancel := context.WithTimeout(ctx, accessRequestJobWindow)
	defer cancel()
	reservation, err := repo.ReserveReportNotice(bounded, reportID, s.now())
	if err != nil || reservation.To == "" {
		return
	}
	message := DeliveryMessage{Kind: AdminReportNotice, To: reservation.To,
		ReportKind: kind, ReportCategory: category, StationID: stationID,
		ReportsNotEmailed: reservation.ReportsNotEmailed,
		Link:              s.Origin + "/admin/reports/" + url.PathEscape(reportID)}
	s.initSecurity()
	s.recoveryMu.Lock()
	defer s.recoveryMu.Unlock()
	if s.recoveryClosed {
		return
	}
	deadline, _ := bounded.Deadline()
	delivery, stop := context.WithDeadline(s.recoveryContext, deadline)
	s.reportNoticeWork.Add(1)
	go func() {
		defer s.reportNoticeWork.Done()
		defer stop()
		if s.send(delivery, message) == nil {
			_ = repo.ReportNoticeSent(delivery, reportID, reservation.SuppressedThrough, s.now())
		}
	}()
}
