package mail

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/AntSan813/rill/internal/auth"
)

func TestAccessRequestMailContentAndDelivery(t *testing.T) {
	for _, item := range []struct {
		kind, subject, text, link string
	}{
		{auth.AccessRequestReceipt, "Your Rill access request", "We received your request.", "https://radio.example/sign-in"},
		{auth.AccessRequestNotice, "New Rill access request", "requester@example.test requested access to Rill.", "https://radio.example/admin/accounts"},
		{auth.AccessAlreadyGranted, "You already have Rill access", "Sign in or reset your password:", "https://radio.example/sign-in"},
	} {
		t.Run(item.kind, func(t *testing.T) {
			address, roots, content := smtpFixture(t, "starttls", false)
			sender, err := New(Config{Address: address, From: "Rill <accounts@example.test>"})
			if err != nil {
				t.Fatal(err)
			}
			sender.tlsConfig.RootCAs = roots
			message := auth.DeliveryMessage{Kind: item.kind, To: "recipient@example.test", Email: "requester@example.test", Link: item.link}
			if err = sender.Send(context.Background(), message); err != nil {
				t.Fatal("access-request message did not reach TLS SMTP fixture", err)
			}
			body := <-content
			for _, text := range []string{"Subject: " + item.subject, item.text, "Content-Type: text/plain; charset=UTF-8"} {
				if !strings.Contains(body, text) {
					t.Fatal("access-request email lost its plain acknowledgement or action")
				}
			}
			if item.kind != auth.AccessRequestReceipt && !strings.Contains(body, item.link) {
				t.Fatal("access-request email lost its action link")
			}
			for _, forbidden := range []string{"AI-hosted", "Mara", "Jules", "expires at"} {
				if strings.Contains(body, forbidden) {
					t.Fatal("access-request email contained unrelated copy")
				}
			}
		})
	}
}

func TestAccessRequestNoticeRejectsUnvalidatedContent(t *testing.T) {
	sender, err := New(Config{Address: "127.0.0.1:1", From: "accounts@example.test"})
	if err != nil {
		t.Fatal(err)
	}
	for _, email := range []string{"", "not-an-address", "Request <request@example.test>", "request@example.test\r\nInjected content"} {
		message := auth.DeliveryMessage{Kind: auth.AccessRequestNotice, To: "admin@example.test", Email: email, Link: "https://radio.example/admin/accounts"}
		if _, _, err := sender.compose(message); !errors.Is(err, ErrDelivery) {
			t.Fatal("notice accepted requester text beyond one validated email")
		}
	}
}
