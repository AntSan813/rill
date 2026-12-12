package mail

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/auth"
)

func TestConfiguration(t *testing.T) {
	if sender, err := New(Config{}); sender != nil || err != nil {
		t.Fatalf("unset mail: %v %v", sender, err)
	}
	for _, c := range []Config{
		{Address: "host", From: "sender@example.com"},
		{Address: "host:0", From: "sender@example.com"},
		{Address: "host:587", From: "sender@example.com\r\nBcc: leak@example.com"},
		{Address: "host:587", From: "sender@example.com", TLSMode: "none"},
		{Address: "host:587", From: "sender@example.com", Username: "private-user"},
	} {
		if _, err := New(c); err == nil || strings.Contains(err.Error(), "private-user") {
			t.Fatalf("invalid configuration was accepted or echoed: %v", err)
		}
	}
	sender, err := New(Config{Address: "mail.example.com:587", From: "Rill <sender@example.com>"})
	if err != nil || sender.config.TLSMode != "starttls" || sender.tlsConfig.InsecureSkipVerify {
		t.Fatalf("TLS defaults: %v", err)
	}
}

func TestEnvDisabledAndPartial(t *testing.T) {
	for _, name := range []string{"FINALFM_SMTP_ADDR", "FINALFM_SMTP_FROM", "FINALFM_SMTP_USERNAME", "FINALFM_SMTP_PASSWORD", "FINALFM_SMTP_TLS"} {
		t.Setenv(name, "")
	}
	if s, err := FromEnv(); s != nil || err != nil {
		t.Fatalf("unset environment: %v", err)
	}
	t.Setenv("FINALFM_SMTP_PASSWORD", "fixture-secret-never-echo")
	if _, err := FromEnv(); err == nil || strings.Contains(err.Error(), "fixture-secret") {
		t.Fatalf("unsafe partial config: %v", err)
	}
}

func accountMessage() auth.DeliveryMessage {
	return auth.DeliveryMessage{Kind: "password_reset", To: "listener@example.com", Link: "https://radio.example/#reset=fixture-token", ExpiresAt: time.Date(2026, 10, 10, 12, 0, 0, 0, time.UTC)}
}

// A loopback SMTP peer exercises the real TLS and DATA boundaries. No external
// service, paid provider or real recipient is used.
func smtpFixture(t *testing.T, mode string, reject bool) (string, *x509.CertPool, <-chan string) {
	t.Helper()
	https := httptest.NewTLSServer(nil)
	cert := https.TLS.Certificates[0]
	roots := x509.NewCertPool()
	roots.AddCert(https.Certificate())
	https.Close()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	content := make(chan string, 1)
	go func() {
		defer close(content)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		tlsConfig := &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
		if mode == "tls" {
			conn = tls.Server(conn, tlsConfig)
		}
		peer := textproto.NewConn(conn)
		if err := peer.PrintfLine("220 fixture ESMTP"); err != nil {
			return
		}
		for {
			line, err := peer.ReadLine()
			if err != nil {
				return
			}
			switch {
			case strings.HasPrefix(line, "EHLO"):
				if mode == "starttls" {
					_ = peer.PrintfLine("250-fixture\r\n250 STARTTLS")
				} else {
					_ = peer.PrintfLine("250 fixture")
				}
			case line == "STARTTLS":
				_ = peer.PrintfLine("220 begin TLS")
				conn = tls.Server(conn, tlsConfig)
				peer = textproto.NewConn(conn)
			case strings.HasPrefix(line, "MAIL FROM:"):
				if reject {
					_ = peer.PrintfLine("550 private smtp detail fixture-token")
					return
				}
				_ = peer.PrintfLine("250 accepted")
			case strings.HasPrefix(line, "RCPT TO:"):
				_ = peer.PrintfLine("250 accepted")
			case line == "DATA":
				_ = peer.PrintfLine("354 send body")
				body, err := io.ReadAll(peer.DotReader())
				if err != nil {
					return
				}
				content <- string(body)
				_ = peer.PrintfLine("250 queued")
			case line == "QUIT":
				_ = peer.PrintfLine("221 bye")
				return
			default:
				_ = peer.PrintfLine("500 unexpected command")
			}
		}
	}()
	return listener.Addr().String(), roots, content
}

func TestSecureSMTPDelivery(t *testing.T) {
	for _, mode := range []string{"starttls", "tls"} {
		t.Run(mode, func(t *testing.T) {
			addr, roots, content := smtpFixture(t, mode, false)
			sender, err := New(Config{Address: addr, From: "Rill <accounts@example.com>", TLSMode: mode})
			if err != nil {
				t.Fatal(err)
			}
			sender.tlsConfig.RootCAs = roots
			if err := sender.Send(context.Background(), accountMessage()); err != nil {
				t.Fatal(err)
			}
			body := <-content
			for _, expected := range []string{"To: <listener@example.com>", "Subject: Reset your Rill password", "https://radio.example/#reset=fixture-token", "10 Oct 2026"} {
				if !strings.Contains(body, expected) {
					t.Errorf("missing %q in fixture email", expected)
				}
			}
		})
	}
}

func TestMailRefusesCleartextAndSanitizesFailure(t *testing.T) {
	for _, item := range []struct {
		mode   string
		reject bool
	}{{"cleartext", false}, {"starttls", true}} {
		addr, roots, content := smtpFixture(t, item.mode, item.reject)
		sender, _ := New(Config{Address: addr, From: "accounts@example.com"})
		sender.tlsConfig.RootCAs = roots
		if err := sender.Send(context.Background(), accountMessage()); !errors.Is(err, ErrDelivery) || strings.Contains(err.Error(), "fixture-token") {
			t.Fatalf("unsanitized failure: %v", err)
		}
		if body := <-content; body != "" {
			t.Fatal("failure delivered a message")
		}
	}
}

func TestMailValidationAndCancellation(t *testing.T) {
	sender, _ := New(Config{Address: "127.0.0.1:1", From: "accounts@example.com"})
	for _, message := range []auth.DeliveryMessage{
		{Kind: "other", To: "listener@example.com", Link: "https://radio.example", ExpiresAt: time.Now()},
		{Kind: "invitation", To: "listener@example.com\r\nBcc: injected@example.com", Link: "https://radio.example", ExpiresAt: time.Now()},
		{Kind: "invitation", To: "listener@example.com", Link: "http://radio.example", ExpiresAt: time.Now()},
	} {
		if _, _, err := sender.compose(message); !errors.Is(err, ErrDelivery) {
			t.Fatal("invalid message accepted")
		}
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	sender.config.Address = listener.Addr().String()
	accepted := make(chan struct{})
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		close(accepted)
		_, _ = io.Copy(io.Discard, conn)
	}()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- sender.Send(ctx, accountMessage()) }()
	select {
	case <-accepted:
	case <-time.After(time.Second):
		t.Fatal("SMTP connection not started")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, ErrDelivery) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled SMTP operation remained blocked")
	}
}
