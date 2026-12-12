package feeds

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"testing"
	"time"
)

func TestArticleCaptureConnectionDropDoesNotRetryWithinAdmission(t *testing.T) {
	// Keep the first connection open, then drop it only after reading its
	// second GET. A replayable request would be sent again on a fresh
	// connection, bypassing the article gate and its request budget.
	var mu sync.Mutex
	var requestTimes []time.Time
	fixtureErrors := make(chan error, 4)
	dial := func(_ context.Context, _, _ string) (net.Conn, error) {
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			_ = server.SetDeadline(time.Now().Add(3 * time.Second))
			reader := bufio.NewReader(server)
			for {
				request, err := http.ReadRequest(reader)
				if err != nil {
					return
				}
				body, err := io.ReadAll(request.Body)
				_ = request.Body.Close()
				if err != nil || request.Method != http.MethodGet || len(body) != 0 || len(request.TransferEncoding) != 0 {
					fixtureErrors <- fmt.Errorf("wire request changed: method=%s body=%q encoding=%v err=%v", request.Method, body, request.TransferEncoding, err)
					return
				}
				mu.Lock()
				requestTimes = append(requestTimes, time.Now())
				count := len(requestTimes)
				mu.Unlock()
				if count == 2 {
					return
				}
				if _, err := io.WriteString(server, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok"); err != nil {
					fixtureErrors <- err
					return
				}
			}
		}()
		return client, nil
	}
	base := newPublicClient(fixtureCheckedDial(func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
	}, dial))
	t.Cleanup(base.CloseIdleConnections)
	const interval = 30 * time.Millisecond
	budget := newFullerBudget(FullerEvidenceLimits{HostInterval: interval, MaxRequests: 2})
	admissions := 0
	client := &http.Client{Transport: articleHostTransport{base: base.Transport, budget: budget, dispatched: func() { admissions++ }}}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	perform := func() error {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://capture-retry.example/article", nil)
		if err != nil {
			return err
		}
		response, err := client.Do(request)
		if err == nil {
			_, err = io.Copy(io.Discard, response.Body)
			_ = response.Body.Close()
		}
		return err
	}
	if err := perform(); err != nil {
		t.Fatal("first request did not establish a reusable connection:", err)
	}
	dropped := perform()
	limited := perform()
	mu.Lock()
	times := append([]time.Time(nil), requestTimes...)
	mu.Unlock()
	if admissions != 2 || len(times) != admissions {
		t.Errorf("wire requests bypassed admissions: requests=%d admissions=%d", len(times), admissions)
	}
	if dropped == nil {
		t.Error("connection drop was retried inside a single admission")
	}
	if !errors.Is(limited, errArticleRefreshLimit) {
		t.Errorf("request beyond the two-admission budget was not rejected: %v", limited)
	}
	for i := 1; i < len(times); i++ {
		if gap := times[i].Sub(times[i-1]); gap < interval {
			t.Errorf("wire requests bypassed host spacing: gap=%s interval=%s", gap, interval)
		}
	}
	select {
	case err := <-fixtureErrors:
		t.Error(err)
	default:
	}
}
