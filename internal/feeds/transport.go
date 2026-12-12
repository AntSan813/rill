package feeds

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/AntSan813/rill/internal/acquisitionurl"
	"github.com/AntSan813/rill/internal/domain"
)

const HTTPRedirectLimit = 3 // Keep every source request on the existing bounded redirect path.

var (
	ErrBlockedRedirect  = errors.New("blocked_redirect")
	ErrTooManyRedirects = errors.New("too_many_redirects")
	ErrTimeout          = errors.New("timeout")
	ErrUnreachable      = errors.New("unreachable")
	ErrTooLarge         = errors.New("too_large")
	ErrNotFeed          = errors.New("not_a_feed")
	ErrNoUsableItems    = errors.New("no_usable_items")
)

type dialFunc func(context.Context, string, string) (net.Conn, error)

var publicHTTPClient = newPublicClient(newPublicDialer().DialContext)

func newPublicDialer() *net.Dialer {
	return &net.Dialer{
		Timeout:        5 * time.Second,
		KeepAlive:      30 * time.Second,
		ControlContext: publicSocketControl,
	}
}

type publicDNSKey struct{}

const (
	dnsPublic  = 1
	dnsBlocked = 2
)

// ControlContext runs for each actual IP, before connect, including both
// Happy Eyeballs racers. Require the complete DNS answer to pass first.
func publicSocketControl(ctx context.Context, _, address string, _ syscall.RawConn) error {
	policy, ok := ctx.Value(publicDNSKey{}).(*atomic.Uint32)
	if !ok || policy.Load() != dnsPublic {
		return acquisitionurl.ErrNotPublic
	}
	target, err := netip.ParseAddrPort(address)
	if err != nil || (target.Port() != 80 && target.Port() != 443) {
		return acquisitionurl.ErrInvalidURL
	}
	if !acquisitionurl.PublicAddress(target.Addr()) {
		return acquisitionurl.ErrNotPublic
	}
	return nil
}

type articleHostGate struct {
	slot    chan struct{}
	started time.Time
}

var articleHosts = struct {
	sync.Mutex
	gates map[string]*articleHostGate
}{gates: map[string]*articleHostGate{}}

func articleHost(host string) *articleHostGate {
	articleHosts.Lock()
	defer articleHosts.Unlock()
	if articleHosts.gates[host] == nil {
		articleHosts.gates[host] = &articleHostGate{slot: make(chan struct{}, 1)}
	}
	return articleHosts.gates[host]
}

// All capture paths and redirect hops share this gate. Holding it through body
// close also prevents slow downloads from overlapping at the same publisher.
type articleHostTransport struct {
	base       http.RoundTripper
	budget     *fullerBudget
	admit      func() error
	dispatched func()
}

func (transport articleHostTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if err := transport.budget.check(); err != nil {
		return nil, err
	}
	host, ok := domain.CanonicalArticleHost(strings.TrimSuffix(request.URL.Hostname(), "."))
	if !ok {
		return nil, errArticleHost
	}
	gate := articleHost(host)
	select {
	case gate.slot <- struct{}{}:
	case <-request.Context().Done():
		return nil, request.Context().Err()
	}
	release := func() { <-gate.slot }
	if delay := time.Until(gate.started.Add(transport.budget.limits.HostInterval)); delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-request.Context().Done():
			release()
			return nil, request.Context().Err()
		}
	}
	if err := request.Context().Err(); err != nil {
		release()
		return nil, err
	}
	if transport.admit != nil {
		if err := transport.admit(); err != nil {
			release()
			return nil, err
		}
	}
	if err := transport.budget.admit(); err != nil {
		release()
		return nil, err
	}
	transport.dispatched()
	ctx, cancel := context.WithTimeout(request.Context(), FullerEvidenceRequestTimeout)
	attempt := request.Clone(ctx)
	// DNS lookup and HTTP's Host writer use different IDNA conversions for
	// Unicode input. Pin both to the identity validated by the allowlist.
	attempt.URL.Host = host
	if port := request.URL.Port(); port != "" {
		attempt.URL.Host = net.JoinHostPort(host, port)
	}
	attempt.Host = attempt.URL.Host
	// A nil/NoBody GET is replayable in net/http even with GetBody unset.
	// Use a fresh, empty, non-rewindable body for every admitted hop, so the
	// transport cannot replay a failed request on a reused connection. The
	// GET remains bodyless on the wire; retries need another gate admission.
	attempt.Body = io.NopCloser(strings.NewReader(""))
	attempt.GetBody = nil
	attempt.ContentLength = 0
	attempt.Header.Del("Idempotency-Key")
	attempt.Header.Del("X-Idempotency-Key")
	response, err := transport.base.RoundTrip(attempt)
	// Start the interval after headers (or a failed connection), so delayed
	// dialing cannot collapse the spacing between actual publisher requests.
	gate.started = time.Now()
	if err != nil {
		cancel()
		release()
		return response, err
	}
	response.Request = attempt
	response.Body = &articleHostBody{ReadCloser: response.Body, release: func() { cancel(); release() }}
	return response, nil
}

type articleHostBody struct {
	io.ReadCloser
	release func()
	once    sync.Once
}

func (body *articleHostBody) Close() error {
	err := body.ReadCloser.Close()
	body.once.Do(body.release)
	return err
}

func newPublicClient(dial dialFunc) *http.Client {
	return &http.Client{
		Timeout: FeedRequestTimeout,
		Transport: &http.Transport{
			// Neither environment proxies nor alternate TLS dialers may bypass
			// the checked destination. Host/SNI still use the original hostname.
			Proxy:                  nil,
			DialContext:            publicDial(dial),
			ForceAttemptHTTP2:      true,
			MaxIdleConns:           16,
			MaxIdleConnsPerHost:    2,
			IdleConnTimeout:        90 * time.Second,
			TLSHandshakeTimeout:    5 * time.Second,
			ResponseHeaderTimeout:  10 * time.Second,
			MaxResponseHeaderBytes: 64 << 10,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > HTTPRedirectLimit {
				return ErrTooManyRedirects
			}
			if err := acquisitionurl.Validate(req.URL.String()); err != nil {
				return ErrBlockedRedirect
			}
			// A feed URL can contain a private subscription token even when it
			// needs no auth header. Never forward it as a redirect Referer.
			req.Header.Del("Referer")
			return nil
		},
	}
}

func publicDial(dial dialFunc) dialFunc {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil || (port != "80" && port != "443") {
			return nil, acquisitionurl.ErrInvalidURL
		}
		var policy atomic.Uint32
		if literal, err := netip.ParseAddr(host); err == nil {
			if !acquisitionurl.PublicAddress(literal) {
				return nil, acquisitionurl.ErrNotPublic
			}
			policy.Store(dnsPublic)
		}
		// Give the hostname to net.Dialer so its default 300 ms Happy Eyeballs
		// fallback can race IPv4 against stalled IPv6. DNSDone validates that
		// actual lookup's complete answer before ControlContext permits a socket.
		// A separate preflight would repeat DNS without protecting another hop.
		ctx = context.WithValue(ctx, publicDNSKey{}, &policy)
		ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{DNSDone: func(info httptrace.DNSDoneInfo) {
			for _, address := range info.Addrs {
				addr, ok := netip.AddrFromSlice(address.IP)
				if !ok || address.Zone != "" || !acquisitionurl.PublicAddress(addr) {
					policy.Store(dnsBlocked)
					return
				}
			}
			if len(info.Addrs) > 0 && info.Err == nil {
				policy.CompareAndSwap(0, dnsPublic)
			}
		}})
		conn, err := dial(ctx, network, address)
		if policy.Load() == dnsBlocked {
			if conn != nil {
				conn.Close()
			}
			return nil, acquisitionurl.ErrNotPublic
		}
		if err != nil {
			return nil, fetchError(err)
		}
		return conn, nil
	}
}

// Fetch errors are persisted in source health. Do not include URLs, DNS answers,
// response bodies or transport diagnostics that may reveal a feed's private URL.
func fetchError(err error) error {
	for _, known := range []error{acquisitionurl.ErrInvalidURL, acquisitionurl.ErrNotPublic, ErrBlockedRedirect, ErrTooManyRedirects, ErrTimeout, ErrUnreachable, ErrRobotsDisallowed, ErrRobotsUnavailable, ErrRedirectNotAllowed, errArticleRefreshLimit, errArticleRefreshTime, context.Canceled} {
		if errors.Is(err, known) {
			return known
		}
	}
	var timeout net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &timeout) && timeout.Timeout() {
		return ErrTimeout
	}
	return ErrUnreachable
}
