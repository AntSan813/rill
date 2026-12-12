package providers

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestGeminiRetryInfoBoundsAndPrivateQuotaDetails(t *testing.T) {
	for _, value := range []struct {
		advice string
		want   time.Duration
	}{
		{"12.75s", 12750 * time.Millisecond}, {"600s", maxRetryAdvice}, {"-1s", 0}, {"invalid", 0},
	} {
		t.Run(value.advice, func(t *testing.T) {
			body := []byte(fmt.Sprintf(`{"error":{"message":"PRIVATE response KEY","details":[{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":%q},{"@type":"type.googleapis.com/google.rpc.QuotaFailure","violations":[{"quotaMetric":"generativelanguage.googleapis.com/requests","quotaId":"RequestsPerMinute","quotaValue":"2","subject":"PRIVATE subject","description":"PRIVATE description","quotaDimensions":{"key":"PRIVATE key"}}]}]}}`, value.advice))
			delay, quotas := geminiRetryDetails(body)
			if delay != value.want || len(quotas) != 1 || quotas[0].metric != "generativelanguage.googleapis.com/requests" || quotas[0].limit != "2" {
				t.Fatalf("unexpected safe metadata: %v %+v", delay, quotas)
			}
			var logs bytes.Buffer
			original := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
			defer slog.SetDefault(original)
			logGeminiQuotas(append(quotas, quotaViolation{"private-fixture-key", "2"}), "private-fixture-key")
			if strings.Contains(logs.String(), "PRIVATE") || strings.Contains(logs.String(), "KEY") || strings.Contains(logs.String(), "private-fixture-key") || !strings.Contains(logs.String(), `"quota_limit":"2"`) {
				t.Fatal("quota log leaked content or omitted limit", logs.String())
			}
		})
	}
	if delay, quotas := geminiRetryDetails([]byte(`not JSON`)); delay != 0 || len(quotas) != 0 {
		t.Fatal("malformed body retained metadata")
	}
}

func TestGeminiTransportHonorsRetryInfoOn429And503(t *testing.T) {
	for _, status := range []int{429, 503} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if calls == 1 {
					w.WriteHeader(status)
					fmt.Fprint(w, `{"error":{"details":[{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"45s"}]}}`)
					return
				}
				fmt.Fprint(w, `{}`)
			}))
			defer server.Close()
			var waited time.Duration
			client := transport{base: server.URL, client: server.Client(), keyHeader: "x-goog-api-key", maxAttempts: 3, retryWait: func(_ context.Context, delay time.Duration) error { waited += delay; return nil }}
			if _, err := client.post(context.Background(), "/fixture", map[string]string{}, 100); err != nil || calls != 2 || waited != 45*time.Second {
				t.Fatal("RetryInfo ignored", calls, waited, err)
			}
		})
	}
}
