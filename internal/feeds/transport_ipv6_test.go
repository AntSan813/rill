package feeds

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/netip"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/acquisitionurl"
	"github.com/AntSan813/rill/internal/domain"
	"golang.org/x/net/dns/dnsmessage"
)

// Supply real net.Resolver answers over pipes, without using external DNS.
func fixtureResolver(t *testing.T, answers []netip.Addr) *net.Resolver {
	t.Helper()
	return &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			_ = server.SetDeadline(time.Now().Add(3 * time.Second))
			var size [2]byte
			if _, err := io.ReadFull(server, size[:]); err != nil {
				return
			}
			query := make([]byte, binary.BigEndian.Uint16(size[:]))
			if _, err := io.ReadFull(server, query); err != nil {
				return
			}
			var request dnsmessage.Message
			if err := request.Unpack(query); err != nil || len(request.Questions) != 1 {
				t.Errorf("invalid fixture DNS query: %v", err)
				return
			}
			question := request.Questions[0]
			response := dnsmessage.Message{
				Header:    dnsmessage.Header{ID: request.ID, Response: true, RecursionAvailable: true},
				Questions: request.Questions,
			}
			for _, addr := range answers {
				header := dnsmessage.ResourceHeader{Name: question.Name, Class: dnsmessage.ClassINET, TTL: 60}
				switch {
				case addr.Is4() && question.Type == dnsmessage.TypeA:
					response.Answers = append(response.Answers, dnsmessage.Resource{Header: header, Body: &dnsmessage.AResource{A: addr.As4()}})
				case addr.Is6() && question.Type == dnsmessage.TypeAAAA:
					response.Answers = append(response.Answers, dnsmessage.Resource{Header: header, Body: &dnsmessage.AAAAResource{AAAA: addr.As16()}})
				}
			}
			wire, err := response.Pack()
			if err != nil {
				t.Errorf("invalid fixture DNS response: %v", err)
				return
			}
			binary.BigEndian.PutUint16(size[:], uint16(len(wire)))
			_, _ = server.Write(append(size[:], wire...))
		}()
		return client, nil
	}}
}

// This explicit local-fixture dial seam maps public addresses onto loopback.
// Hide tracing values while preserving cancellation/deadlines, so fixture DNS
// does not masquerade as the production dialer's public DNS answer.
type localDialContext struct{ context.Context }

func (localDialContext) Value(any) any { return nil }

func TestFetchRacesIPv4PastBlackholedIPv6(t *testing.T) {
	for _, kind := range []string{"feed", "article"} {
		t.Run(kind, func(t *testing.T) {
			var requests, ipv6 atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if kind == "feed" {
					w.Header().Set("Content-Type", "application/rss+xml")
					_, _ = io.WriteString(w, "<rss><channel></channel></rss>")
				} else {
					w.Header().Set("Content-Type", "text/html")
					_, _ = io.WriteString(w, "<article>"+articleFixtureText+"</article>")
				}
			}))
			defer server.Close()
			_, port, _ := net.SplitHostPort(server.Listener.Addr().String())
			dialer := &net.Dialer{
				Timeout: 5 * time.Second,
				// ::1 sorts first on hosts with IPv6 loopback. The hook makes
				// all four IPv6 candidates black holes before any connect.
				Resolver: fixtureResolver(t, []netip.Addr{
					netip.MustParseAddr("::1"), netip.MustParseAddr("::2"),
					netip.MustParseAddr("::3"), netip.MustParseAddr("::4"),
					netip.MustParseAddr("127.0.0.1"),
				}),
				ControlContext: func(ctx context.Context, network, _ string, _ syscall.RawConn) error {
					if network == "tcp6" {
						ipv6.Add(1)
						<-ctx.Done()
						return ctx.Err()
					}
					return nil
				},
			}
			lookup := func(context.Context, string, string) ([]netip.Addr, error) {
				return []netip.Addr{
					netip.MustParseAddr("2606:4700::1"), netip.MustParseAddr("2606:4700::2"),
					netip.MustParseAddr("2606:4700::3"), netip.MustParseAddr("2606:4700::4"),
					netip.MustParseAddr("8.8.8.8"),
				}, nil
			}
			dial := func(ctx context.Context, network, address string) (net.Conn, error) {
				host, _, err := net.SplitHostPort(address)
				if err != nil {
					return nil, err
				}
				if addr, err := netip.ParseAddr(host); err == nil {
					if addr.Is6() {
						host = "::1"
					} else {
						host = "127.0.0.1"
					}
				}
				return dialer.DialContext(localDialContext{ctx}, network, net.JoinHostPort(host, port))
			}
			httpClient := newPublicClient(fixtureCheckedDial(lookup, dial))
			defer httpClient.CloseIdleConnections()
			ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
			defer cancel()
			started := time.Now()
			client := Client{HTTP: httpClient, ArticleLimits: FullerEvidenceLimits{HostInterval: time.Nanosecond}}
			if kind == "feed" {
				_, err := client.Fetch(ctx, Feed{Name: "Fixture", URL: "http://news.example/rss"}, time.Now())
				if err != nil {
					t.Fatalf("IPv6 black hole prevented IPv4 fetch: %v", err)
				}
			} else {
				report := feedReport()
				report.URL = "http://news.example/article"
				evidence := client.EnrichReports(ctx, permittedSource(), []domain.Article{report}, nil)[0].FullerEvidence
				if evidence.Status != "acquired" {
					t.Fatalf("IPv6 black hole prevented IPv4 article capture: %+v", evidence)
				}
			}
			elapsed := time.Since(started)
			if elapsed >= 1200*time.Millisecond || ipv6.Load() == 0 || requests.Load() != 1 {
				t.Fatalf("fallback did not race stalled IPv6: elapsed=%v IPv6=%d requests=%d", elapsed, ipv6.Load(), requests.Load())
			}
			t.Logf("IPv4 %s succeeded in %v with IPv6 blocked", kind, elapsed)
		})
	}
}

func TestSocketGuardRejectsPrivateDestinationsAndChangedDNS(t *testing.T) {
	for _, denied := range []string{"10.0.0.1", "127.0.0.1", "169.254.169.254", "::1", "fe80::1", "fc00::1", "::ffff:192.168.1.1"} {
		for _, scenario := range []string{"socket", "dns", "mixed-dns"} {
			t.Run(denied+"/"+scenario, func(t *testing.T) {
				dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
					answers := []net.IPAddr{{IP: net.ParseIP("8.8.8.8")}}
					target := net.JoinHostPort(denied, "443")
					if scenario == "dns" {
						answers = []net.IPAddr{{IP: net.ParseIP(denied)}}
					} else if scenario == "mixed-dns" {
						answers = append(answers, net.IPAddr{IP: net.ParseIP(denied)})
						// Even the public candidate must be refused for mixed DNS.
						target = "8.8.8.8:443"
					}
					httptrace.ContextClientTrace(ctx).DNSDone(httptrace.DNSDoneInfo{Addrs: answers})
					return nil, publicSocketControl(ctx, "tcp", target, nil)
				}
				_, err := publicDial(dial)(context.Background(), "tcp", "feeds.example:443")
				if !errors.Is(err, acquisitionurl.ErrNotPublic) {
					t.Fatalf("non-public destination escaped %s guard: %v", scenario, err)
				}
			})
		}
	}
}

func TestStandardDialerChecksActualDNSBeforeConnect(t *testing.T) {
	for _, scenario := range []string{"public", "private", "mixed"} {
		t.Run(scenario, func(t *testing.T) {
			answers := []netip.Addr{netip.MustParseAddr("8.8.8.8")}
			if scenario == "private" {
				answers = []netip.Addr{netip.MustParseAddr("::1")}
			} else if scenario == "mixed" {
				answers = append(answers, netip.MustParseAddr("::1"))
			}
			var permitted atomic.Int32
			dialer := newPublicDialer()
			dialer.Resolver = fixtureResolver(t, answers)
			control := dialer.ControlContext
			dialer.ControlContext = func(ctx context.Context, network, address string, conn syscall.RawConn) error {
				if err := control(ctx, network, address, conn); err != nil {
					return err
				}
				permitted.Add(1)
				return errors.New("fixture stops before connect")
			}
			_, err := publicDial(dialer.DialContext)(context.Background(), "tcp", "feeds.example:443")
			if scenario == "public" {
				if !errors.Is(err, ErrUnreachable) || permitted.Load() == 0 {
					t.Fatalf("actual public DNS never passed socket guard: allowed=%d err=%v", permitted.Load(), err)
				}
			} else if !errors.Is(err, acquisitionurl.ErrNotPublic) || permitted.Load() != 0 {
				t.Fatalf("changed %s DNS reached connect: allowed=%d err=%v", scenario, permitted.Load(), err)
			}
		})
	}
}

func TestSocketGuardRequiresCompleteDNSValidation(t *testing.T) {
	for _, scenario := range []string{"missing", "empty", "public", "mixed-then-public", "literal"} {
		t.Run(scenario, func(t *testing.T) {
			dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
				done := httptrace.ContextClientTrace(ctx).DNSDone
				if scenario == "empty" {
					done(httptrace.DNSDoneInfo{})
				}
				if scenario == "mixed-then-public" {
					done(httptrace.DNSDoneInfo{Addrs: []net.IPAddr{{IP: net.ParseIP("8.8.8.8")}, {IP: net.ParseIP("::1")}}})
				}
				if scenario == "public" || scenario == "mixed-then-public" {
					done(httptrace.DNSDoneInfo{Addrs: []net.IPAddr{{IP: net.ParseIP("8.8.8.8")}}})
				}
				return nil, publicSocketControl(ctx, "tcp4", "8.8.8.8:443", nil)
			}
			host := "feeds.example:443"
			if scenario == "literal" {
				host = "8.8.8.8:443"
			}
			_, err := publicDial(dial)(context.Background(), "tcp", host)
			wantBlocked := scenario != "public" && scenario != "literal"
			if wantBlocked && !errors.Is(err, acquisitionurl.ErrNotPublic) || !wantBlocked && err != nil {
				t.Fatalf("DNS validation %s: %v", scenario, err)
			}
		})
	}
}
