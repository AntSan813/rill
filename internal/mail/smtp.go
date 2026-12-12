// Package mail delivers account messages through a configured SMTP service.
// It does not own accounts, generate tokens or write message content to logs.
package mail

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	netmail "net/mail"
	"net/smtp"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/auth"
)

var ErrDelivery = errors.New("account email could not be delivered")

type Config struct {
	Address, From, Username, Password, TLSMode string
}

type Sender struct {
	config    Config
	from      *netmail.Address
	host      string
	tlsConfig *tls.Config
}

// FromEnv validates configuration without connecting to the mail service.
// An entirely unset configuration leaves delivery disabled.
func FromEnv() (*Sender, error) {
	return New(Config{
		Address: os.Getenv("FINALFM_SMTP_ADDR"), From: os.Getenv("FINALFM_SMTP_FROM"),
		Username: os.Getenv("FINALFM_SMTP_USERNAME"), Password: os.Getenv("FINALFM_SMTP_PASSWORD"),
		TLSMode: os.Getenv("FINALFM_SMTP_TLS"),
	})
}

func New(config Config) (*Sender, error) {
	if config == (Config{}) {
		return nil, nil
	}
	host, portText, err := net.SplitHostPort(config.Address)
	port, portErr := strconv.Atoi(portText)
	if err != nil || portErr != nil || host == "" || port < 1 || port > 65535 {
		return nil, errors.New("FINALFM_SMTP_ADDR must contain a hostname and numeric port")
	}
	from, err := netmail.ParseAddress(config.From)
	if err != nil || strings.ContainsAny(config.From, "\r\n") {
		return nil, errors.New("FINALFM_SMTP_FROM must be one valid sender address")
	}
	if (config.Username == "") != (config.Password == "") {
		return nil, errors.New("configure both FINALFM_SMTP_USERNAME and FINALFM_SMTP_PASSWORD")
	}
	if config.TLSMode == "" {
		config.TLSMode = "starttls"
	}
	if config.TLSMode != "starttls" && config.TLSMode != "tls" {
		return nil, errors.New("FINALFM_SMTP_TLS must be starttls or tls")
	}
	return &Sender{config: config, from: from, host: host, tlsConfig: &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}}, nil
}

func (s *Sender) Send(ctx context.Context, message auth.DeliveryMessage) error {
	if s == nil {
		return ErrDelivery
	}
	recipient, content, err := s.compose(message)
	if err != nil {
		return ErrDelivery
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", s.config.Address)
	if err != nil {
		return ErrDelivery
	}
	defer conn.Close()
	rawConn := conn
	stop := context.AfterFunc(ctx, func() { _ = rawConn.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return ErrDelivery
	}
	if s.config.TLSMode == "tls" {
		tlsConn := tls.Client(conn, s.tlsConfig.Clone())
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			return ErrDelivery
		}
		conn = tlsConn
	}
	client, err := smtp.NewClient(conn, s.host)
	if err != nil {
		return ErrDelivery
	}
	defer client.Close()
	if s.config.TLSMode == "starttls" {
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return ErrDelivery
		}
		if err := client.StartTLS(s.tlsConfig.Clone()); err != nil {
			return ErrDelivery
		}
	}
	if s.config.Username != "" {
		if err := client.Auth(smtp.PlainAuth("", s.config.Username, s.config.Password, s.host)); err != nil {
			return ErrDelivery
		}
	}
	if err := client.Mail(s.from.Address); err != nil {
		return ErrDelivery
	}
	if err := client.Rcpt(recipient.Address); err != nil {
		return ErrDelivery
	}
	writer, err := client.Data()
	if err != nil {
		return ErrDelivery
	}
	if _, err := writer.Write([]byte(content)); err != nil {
		_ = writer.Close()
		return ErrDelivery
	}
	if err := writer.Close(); err != nil {
		return ErrDelivery
	}
	// DATA acceptance is the delivery result. A lost QUIT reply must not turn
	// an accepted message into a failed attempt and encourage duplicate sends.
	_ = client.Quit()
	return nil
}

func (s *Sender) compose(message auth.DeliveryMessage) (*netmail.Address, string, error) {
	recipient, err := netmail.ParseAddress(message.To)
	link, linkErr := url.Parse(message.Link)
	if err != nil || recipient.Address != message.To || strings.ContainsAny(message.To+message.Link, "\r\n") || linkErr != nil || link.Scheme != "https" || link.Hostname() == "" || link.User != nil {
		return nil, "", ErrDelivery
	}
	var subject, action, body string
	switch message.Kind {
	case "invitation":
		subject, action = "Your Rill invitation", "Accept your invitation and set your password"
	case "password_reset":
		subject, action = "Reset your Rill password", "Reset your password"
	case auth.AccessRequestReceipt:
		subject = "Your Rill access request"
		body = "We received your request. We'll email you an invitation when access is available.\r\n"
	case auth.AccessRequestNotice:
		email, emailErr := auth.NormalizeEmail(message.Email)
		if emailErr != nil || email != message.Email {
			return nil, "", ErrDelivery
		}
		subject = "New Rill access request"
		body = fmt.Sprintf("%s requested access to Rill.\r\n\r\nReview in Admin > Accounts:\r\n%s\r\n", email, message.Link)
	case auth.AccessAlreadyGranted:
		subject = "You already have Rill access"
		body = fmt.Sprintf("You already have a Rill account. Sign in or reset your password:\r\n\r\n%s\r\n", message.Link)
	case auth.AdminReportNotice:
		if !validReportNotice(message) {
			return nil, "", ErrDelivery
		}
		subject = "New Rill listener report"
		category, station := message.ReportCategory, message.StationID
		if category == "" {
			category = "unspecified"
		}
		if station == "" {
			station = "none"
		}
		body = fmt.Sprintf("Kind: %s\r\nCategory: %s\r\nStation: %s\r\n\r\nReview in Admin > Reports:\r\n%s\r\n", message.ReportKind, category, station, message.Link)
		if message.ReportsNotEmailed > 0 {
			body += fmt.Sprintf("\r\nReports not emailed due to notice limits: %d\r\n", message.ReportsNotEmailed)
		}
	default:
		return nil, "", ErrDelivery
	}
	if action != "" {
		if message.ExpiresAt.IsZero() {
			return nil, "", ErrDelivery
		}
		body = fmt.Sprintf("%s:\r\n\r\n%s\r\n\r\nThis link expires at %s.\r\nIf you did not request this message, you can ignore it.\r\n", action, message.Link, message.ExpiresAt.UTC().Format(time.RFC1123))
	}
	content := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n%s", s.from.String(), recipient.String(), subject, time.Now().UTC().Format(time.RFC1123Z), body)
	return recipient, content, nil
}

func validReportNotice(message auth.DeliveryMessage) bool {
	if message.ReportsNotEmailed < 0 {
		return false
	}
	if message.ReportKind != "problem" && message.ReportKind != "idea" {
		return false
	}
	switch message.ReportCategory {
	case "playback", "audio", "content", "account", "other":
	case "":
		if message.ReportKind != "idea" {
			return false
		}
	default:
		return false
	}
	// Station identity comes from the committed report, never its description.
	return !strings.ContainsAny(message.StationID, "\r\n\x00")
}
