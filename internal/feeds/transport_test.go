package feeds

import (
	"bufio"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/acquisitionurl"
)

// Simulate the actual dialer's DNSDone and socket-control callbacks in tests
// that serve HTTP over pipes. Production uses net.Dialer directly, without a
// separate lookup or a fixture override of its socket checks.
func fixtureCheckedDial(lookup func(context.Context, string, string) ([]netip.Addr, error), dial dialFunc) dialFunc {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		if _, err := netip.ParseAddr(host); err != nil {
			answers, lookupErr := lookup(ctx, "ip", host)
			info := httptrace.DNSDoneInfo{Err: lookupErr}
			for _, answer := range answers {
				info.Addrs = append(info.Addrs, net.IPAddr{IP: net.IP(answer.AsSlice())})
			}
			httptrace.ContextClientTrace(ctx).DNSDone(info)
			if lookupErr != nil {
				return nil, lookupErr
			}
			if len(answers) == 0 {
				return nil, ErrUnreachable
			}
			if err := publicSocketControl(ctx, network, net.JoinHostPort(answers[0].String(), port), nil); err != nil {
				return nil, err
			}
		}
		return dial(ctx, network, address)
	}
}

func TestDialChecksAllResolvedAddressesAndDelegatesTheHostname(t *testing.T) {
	ctx := context.Background()
	for _, denied := range []string{"127.0.0.1", "10.0.0.1", "169.254.169.254", "::1", "fe80::1", "::ffff:192.168.1.1", "fc00::1", "64:ff9b::7f00:1"} {
		t.Run(denied, func(t *testing.T) {
			lookup := func(context.Context, string, string) ([]netip.Addr, error) {
				return []netip.Addr{netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr(denied)}, nil
			}
			dials := 0
			dial := func(context.Context, string, string) (net.Conn, error) { dials++; return nil, errors.New("unused") }
			_, err := publicDial(fixtureCheckedDial(lookup, dial))(ctx, "tcp", "feeds.example:443")
			if !errors.Is(err, acquisitionurl.ErrNotPublic) || dials != 0 {
				t.Fatalf("private target reached dial: calls=%d err=%v", dials, err)
			}
		})
	}
	lookups := 0
	lookup := func(context.Context, string, string) ([]netip.Addr, error) {
		lookups++
		// The injected dialer must receive the hostname to race both families.
		// Actual socket checks protect its subsequent DNS lookup (tested below).
		if lookups > 1 {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		}
		return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
	}
	var target string
	dial := func(_ context.Context, _ string, addr string) (net.Conn, error) {
		target = addr
		return nil, errors.New("fixture unreachable")
	}
	_, _ = publicDial(fixtureCheckedDial(lookup, dial))(ctx, "tcp", "feeds.example:443")
	if lookups != 1 || target != "feeds.example:443" {
		t.Fatalf("did not delegate the hostname: lookups=%d target=%s", lookups, target)
	}
}

// Exercise the real HTTP client's redirect machinery over in-memory connections.
// No public or loopback network socket is opened by these transport checks.
func redirectClient(t *testing.T, location func(*http.Request) string) (*http.Client, *atomic.Int32) {
	t.Helper()
	var dials atomic.Int32
	lookup := func(_ context.Context, _, host string) ([]netip.Addr, error) {
		if host == "private.example" {
			return []netip.Addr{netip.MustParseAddr("10.0.0.1")}, nil
		}
		if host == "mixed.example" {
			return []netip.Addr{netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr("fc00::1")}, nil
		}
		return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
	}
	dial := func(_ context.Context, _ string, addr string) (net.Conn, error) {
		if addr != "feeds.example:80" {
			return nil, fmt.Errorf("unexpected fixture target")
		}
		dials.Add(1)
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			_ = server.SetDeadline(time.Now().Add(3 * time.Second))
			request, err := http.ReadRequest(bufio.NewReader(server))
			if err != nil {
				return
			}
			defer request.Body.Close()
			fmt.Fprintf(server, "HTTP/1.1 302 Found\r\nLocation: %s\r\nContent-Length: 0\r\nConnection: close\r\n\r\n", location(request))
		}()
		return client, nil
	}
	client := newPublicClient(fixtureCheckedDial(lookup, dial))
	t.Cleanup(client.CloseIdleConnections)
	return client, &dials
}

func TestRedirectsCannotEscapePublicBoundaryOrLoopIndefinitely(t *testing.T) {
	for _, target := range []string{"http://169.254.169.254/private?token=hidden", "http://127.0.0.1/", "http://10.0.0.1/", "http://[::1]/", "http://[fe80::1]/", "http://[fc00::1]/", "http://[::ffff:127.0.0.1]/", "http://feeds.example:8080/", "file:///etc/passwd"} {
		t.Run(target, func(t *testing.T) {
			client, dials := redirectClient(t, func(*http.Request) string { return target })
			_, err := (Client{HTTP: client}).Fetch(context.Background(), Feed{Name: "Fixture", URL: "http://feeds.example/rss"}, time.Now())
			if !errors.Is(err, ErrBlockedRedirect) || dials.Load() != 1 || strings.Contains(err.Error(), "hidden") {
				t.Fatalf("redirect escaped or revealed its URL: calls=%d err=%v", dials.Load(), err)
			}
		})
	}
	for _, target := range []string{"http://private.example/?token=hidden", "http://mixed.example/?token=hidden"} {
		t.Run(target, func(t *testing.T) {
			client, dials := redirectClient(t, func(*http.Request) string { return target })
			_, err := (Client{HTTP: client}).Fetch(context.Background(), Feed{Name: "Fixture", URL: "http://feeds.example/rss"}, time.Now())
			if !errors.Is(err, acquisitionurl.ErrNotPublic) || dials.Load() != 1 || strings.Contains(err.Error(), "hidden") {
				t.Fatalf("redirect DNS escaped public policy: calls=%d err=%v", dials.Load(), err)
			}
		})
	}
	var referred atomic.Bool
	client, dials := redirectClient(t, func(req *http.Request) string {
		if req.Header.Get("Referer") != "" {
			referred.Store(true)
		}
		return "http://feeds.example/again"
	})
	_, err := (Client{HTTP: client}).Fetch(context.Background(), Feed{Name: "Fixture", URL: "http://feeds.example/rss?token=hidden"}, time.Now())
	if !errors.Is(err, ErrTooManyRedirects) || dials.Load() != 4 || referred.Load() {
		t.Fatalf("redirect budget/privacy failed: calls=%d referer=%v err=%v", dials.Load(), referred.Load(), err)
	}
}

func TestGuardIgnoresProxyEnvironmentAndKeepsDeadlines(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:8118")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:8118")
	client := newPublicClient(nil)
	transport := client.Transport.(*http.Transport)
	if transport.Proxy != nil || client.Jar != nil || client.Timeout != 20*time.Second || transport.DialTLSContext != nil {
		t.Fatal("guarded client permits proxy, cookie state, alternate TLS dial or unbounded requests")
	}
	lookup := func(ctx context.Context, _, _ string) ([]netip.Addr, error) { <-ctx.Done(); return nil, ctx.Err() }
	client = newPublicClient(fixtureCheckedDial(lookup, func(context.Context, string, string) (net.Conn, error) {
		t.Fatal("expired lookup dialed")
		return nil, nil
	}))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	_, err := (Client{HTTP: client}).Fetch(ctx, Feed{Name: "Fixture", URL: "http://feeds.example/rss?token=hidden"}, time.Now())
	if !errors.Is(err, ErrTimeout) || strings.Contains(err.Error(), "hidden") {
		t.Fatalf("deadline or redaction failed: %v", err)
	}
}

func TestBodyLimitAppliesAfterDecompressionAndMissingDatesStayUnknown(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		compressed := gzip.NewWriter(w)
		_, _ = io.WriteString(compressed, strings.Repeat("x", FeedBodyLimit+1))
		_ = compressed.Close()
	}))
	defer server.Close()
	_, err := (Client{HTTP: server.Client()}).Fetch(context.Background(), Feed{Name: "Fixture", URL: server.URL}, time.Now())
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("decompressed body escaped limit: %v", err)
	}
	values, err := Parse([]byte(`<rss><channel><item><title>Undated report</title><link>https://example.com/report</link></item></channel></rss>`), Feed{Name: "Fixture"}, time.Now(), 20)
	if !errors.Is(err, ErrNoUsableItems) || len(values) != 0 {
		t.Fatalf("undated evidence became a healthy empty feed: %+v %v", values, err)
	}
	values, err = Parse([]byte(`<rss><channel></channel></rss>`), Feed{Name: "Fixture"}, time.Now(), 20)
	if err != nil || len(values) != 0 {
		t.Fatalf("legitimately empty feed rejected: %+v %v", values, err)
	}
}
