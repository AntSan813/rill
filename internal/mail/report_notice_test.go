package mail

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/auth"
)

func TestReportNoticeMailContentExcludesDescription(t *testing.T) {
	addr, roots, content := smtpFixture(t, "starttls", false)
	sender, err := New(Config{Address: addr, From: "Rill <accounts@example.com>"})
	if err != nil {
		t.Fatal(err)
	}
	sender.tlsConfig.RootCAs = roots
	message := auth.DeliveryMessage{Kind: auth.AdminReportNotice, To: "admin@example.com", Link: "https://radio.example/admin/reports/report-1", ReportKind: "problem", ReportCategory: "audio", StationID: "station-1", Email: "PRIVATE_DESCRIPTION_SENTINEL", ReportsNotEmailed: 17}
	if err := sender.Send(context.Background(), message); err != nil {
		t.Fatal(err)
	}
	body := <-content
	for _, want := range []string{"Subject: New Rill listener report", "Kind: problem", "Category: audio", "Station: station-1", message.Link, "Reports not emailed due to notice limits: 17"} {
		if !strings.Contains(body, want) {
			t.Errorf("report notice missing %q", want)
		}
	}
	if strings.Contains(body, message.Email) {
		t.Fatal("user-authored description entered notice mail")
	}
	message.ReportKind, message.ReportCategory, message.StationID = "idea", "", ""
	if _, body, err := sender.compose(message); err != nil || !strings.Contains(body, "Category: unspecified") || !strings.Contains(body, "Station: none") {
		t.Fatal("general idea notice missing", err)
	}
}

func TestReportNoticeMailRejectsInvalidStructuredFields(t *testing.T) {
	sender, err := New(Config{Address: "127.0.0.1:1", From: "accounts@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	base := auth.DeliveryMessage{Kind: auth.AdminReportNotice, To: "admin@example.com", Link: "https://radio.example/admin/reports/report-1", ReportKind: "problem", ReportCategory: "other"}
	for _, value := range []auth.DeliveryMessage{
		func() auth.DeliveryMessage { m := base; m.ReportsNotEmailed = -1; return m }(),
		func() auth.DeliveryMessage { m := base; m.ReportKind = "invalid"; return m }(),
		func() auth.DeliveryMessage { m := base; m.ReportCategory = ""; return m }(),
		func() auth.DeliveryMessage { m := base; m.ReportCategory = "private text"; return m }(),
		func() auth.DeliveryMessage { m := base; m.StationID = "station\r\nprivate text"; return m }(),
	} {
		if _, _, err := sender.compose(value); !errors.Is(err, ErrDelivery) {
			t.Fatal("invalid report notice accepted", err)
		}
	}
}
