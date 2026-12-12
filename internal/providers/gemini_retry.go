package providers

import (
	"encoding/json"
	"log/slog"
	"regexp"
	"strings"
	"time"
)

const maxRetryAdvice = 5 * time.Minute

type quotaViolation struct{ metric, limit string }

var safeQuotaName = regexp.MustCompile(`^[A-Za-z0-9_./-]{1,256}$`)

// Only standard retry advice and safe quota identifiers leave the body parser.
// Subject, dimensions, descriptions and error messages can contain private data.
func geminiRetryDetails(body []byte) (time.Duration, []quotaViolation) {
	var response struct {
		Error struct {
			Details []struct {
				Type       string `json:"@type"`
				RetryDelay string `json:"retryDelay"`
				Violations []struct {
					Metric string          `json:"quotaMetric"`
					ID     string          `json:"quotaId"`
					Value  json.RawMessage `json:"quotaValue"`
				} `json:"violations"`
			} `json:"details"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &response) != nil {
		return 0, nil
	}
	delay := time.Duration(0)
	quotas := []quotaViolation{}
	for _, detail := range response.Error.Details {
		switch detail.Type {
		case "type.googleapis.com/google.rpc.RetryInfo":
			if value, err := time.ParseDuration(detail.RetryDelay); err == nil && value > 0 {
				delay = max(delay, min(value, maxRetryAdvice))
			}
		case "type.googleapis.com/google.rpc.QuotaFailure":
			for _, violation := range detail.Violations {
				limit := violation.ID
				if len(violation.Value) > 0 {
					var value string
					if json.Unmarshal(violation.Value, &value) == nil {
						limit = value
					} else {
						limit = string(violation.Value)
					}
				}
				if safeQuotaName.MatchString(violation.Metric) && safeQuotaName.MatchString(limit) {
					quotas = append(quotas, quotaViolation{violation.Metric, limit})
				}
			}
		}
	}
	return delay, quotas
}

func logGeminiQuotas(quotas []quotaViolation, key string) {
	for _, quota := range quotas {
		if key != "" && (strings.Contains(quota.metric, key) || strings.Contains(quota.limit, key)) {
			continue
		}
		slog.Warn("Gemini quota reached", "quota_metric", quota.metric, "quota_limit", quota.limit)
	}
}
