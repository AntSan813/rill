package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/usage"
)

type transport struct {
	base           string
	key            string
	keyHeader      string
	providerName   string
	apiType        string
	requestOptions ProviderRequestOptions
	modelMetadata  func(string) (discoveredModel, bool)
	client         *http.Client
	maxAttempts    int
	maxRetryWait   time.Duration
	requestTimeout time.Duration
	retryWait      func(context.Context, time.Duration) error
	retryNow       func() time.Time
	recorder       usage.Recorder
	admission      *usage.Gate
	pacer          *requestPacer
}

func (t transport) post(ctx context.Context, path string, payload any, limit int64) ([]byte, error) {
	return t.postChecked(ctx, path, payload, limit, nil, nil, 0)
}

// postJSON may safely regenerate pure JSON after an explicit output-limit
// stop. All attempts (HTTP retries included) share one count and admission gate.
func (t transport) postJSON(ctx context.Context, path string, payload map[string]any, limit int64, decode func([]byte) (json.RawMessage, error), budget map[string]any, budgetKey string, ceiling int, validate func(json.RawMessage) error) (json.RawMessage, error) {
	check := func(raw []byte) ([]byte, error) {
		value, err := decode(raw)
		if err == nil && validate != nil {
			err = validate(value)
		}
		if limitError := new(OutputLimitError); errors.As(err, &limitError) {
			limitError.OutputTokens, _ = budget[budgetKey].(int)
		}
		return value, err
	}
	grow := func() bool {
		current, _ := budget[budgetKey].(int)
		if current >= ceiling {
			return false
		}
		budget[budgetKey] = min(max(current*2, current+2048), ceiling)
		return true
	}
	malformedRetries := 0
	if validate != nil {
		malformedRetries = MalformedJSONRetries
	}
	return t.postChecked(ctx, path, payload, limit, check, grow, malformedRetries)
}

func (t transport) postChecked(ctx context.Context, path string, payload any, limit int64, check func([]byte) ([]byte, error), grow func() bool, malformedRetries int) ([]byte, error) {
	t = t.forOperation(ctx)
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	attempts := min(max(t.maxAttempts, 1), 10)
	// Matching receipts own retries across source checks, preserving one charged dispatch per attempt.
	if matchingRequest(ctx) {
		attempts = domain.StoryMatchTransportAttempts
	}
	waitBudget := t.maxRetryWait
	if waitBudget <= 0 {
		waitBudget = maxRetryWait
	}
	waited := time.Duration(0)
	for attempt := 0; attempt < attempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if t.admission != nil {
			ctx = usage.WithRequestEstimate(ctx, requestEstimate(path, data))
		}
		if t.pacer != nil {
			grant, _ := ctx.Value(pacingGrantKey{}).(*pacingGrant)
			if grant == nil || grant.pacer != t.pacer || !grant.used.CompareAndSwap(false, true) {
				started := t.pacer.now()
				if err := t.pacer.acquireWithin(ctx, waitBudget-waited); err != nil {
					return nil, err
				}
				waited += max(t.pacer.now().Sub(started), 0)
			} else {
				waited += grant.waited
			}
		}
		result, err := t.postAttempt(ctx, path, data, limit, attempt)
		if err == nil && check != nil {
			result, err = check(result)
			if errors.Is(err, ErrMalformed) && malformedRetries > 0 {
				malformedRetries--
				// Only a malformed answer adds this allowance; HTTP/output-limit
				// retries retain their existing shared attempt budget.
				attempts++
				continue
			}
			var exhausted *OutputLimitError
			if errors.As(err, &exhausted) && attempt+1 < attempts && grow != nil && grow() {
				// No tools or writes were dispatched, and no incomplete JSON
				// reaches callers. Regenerate with new admitted output bounds.
				data, err = json.Marshal(payload)
				if err != nil {
					return nil, err
				}
				continue
			}
		}
		if err == nil {
			return result, nil
		}
		var failure *RequestError
		// Network/read failures may follow billable work. Only known transient
		// HTTP responses are retried, each with a new reservation.
		if !errors.As(err, &failure) || failure.Status == 0 || !failure.Transient || attempt+1 == attempts {
			return nil, err
		}
		delay := t.backoff(attempt, failure.Status, failure.RetryAfter)
		// Never shorten Retry-After to squeeze in a paid attempt; leave
		// useful execution time before the containing job's deadline.
		if delay > waitBudget-waited {
			return nil, err
		}
		if deadline, ok := ctx.Deadline(); ok && delay+5*time.Second >= deadline.Sub(t.now()) {
			return nil, err
		}
		wait := t.retryWait
		if wait == nil {
			wait = waitRetry
		}
		if err := wait(ctx, delay); err != nil {
			return nil, err
		}
		waited += delay
	}
	return nil, &RequestError{Transient: true}
}

func (t transport) postAttempt(ctx context.Context, path string, data []byte, limit int64, attempt int) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(t.base, "/")+path, bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("invalid provider URL")
	}
	req.Header.Set("Content-Type", "application/json")
	if t.apiType == "openai-compatible" || t.providerName == "openrouter" {
		req.Header.Set("HTTP-Referer", publicReferer())
		req.Header.Set("X-Title", "Rill")
	}
	if t.key != "" {
		if t.keyHeader != "" {
			req.Header.Set(t.keyHeader, t.key)
		} else {
			req.Header.Set("Authorization", "Bearer "+t.key)
		}
	}
	client := t.client
	if t.admission != nil {
		var release func()
		ctx, release, err = t.admission.BeginAttempt(ctx, attempt+1)
		if err != nil {
			return nil, err
		}
		defer release()
		req = req.WithContext(ctx)
		// A 307/308 must not replay a paid POST outside attempt admission.
		copy := *client
		copy.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		client = &copy
	}
	if t.requestTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, t.requestTimeout)
		defer cancel()
		req = req.WithContext(ctx)
		copy := *client
		copy.Timeout = t.requestTimeout
		client = &copy
	}
	started := time.Now()
	response, err := client.Do(req)
	if err != nil {
		outcome := "network_error"
		if ctx.Err() != nil {
			outcome = "canceled"
		}
		t.record(ctx, started, attempt, 0, outcome, nil)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &RequestError{Transient: true}
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		failure := &RequestError{Status: response.StatusCode, RetryAfter: retryAfter(response.Header.Get("Retry-After"), t.now()), Transient: transientStatus(response.StatusCode)}
		if t.pacer != nil && (response.StatusCode == 429 || response.StatusCode == 503) {
			t.pacer.limited(failure.RetryAfter)
		}
		body, readErr := io.ReadAll(io.LimitReader(response.Body, (64<<10)+1))
		response.Body.Close()
		if readErr != nil || len(body) > 64<<10 {
			t.record(ctx, started, attempt, response.StatusCode, "read_error", nil)
		} else {
			if t.keyHeader == "x-goog-api-key" && (response.StatusCode == 429 || response.StatusCode == 503) {
				advice, quotas := geminiRetryDetails(body)
				failure.RetryAfter = max(failure.RetryAfter, advice)
				if t.pacer != nil {
					t.pacer.honorAdvice(failure.RetryAfter)
				}
				logGeminiQuotas(quotas, t.key)
			}
			t.record(ctx, started, attempt, response.StatusCode, "http_error", body)
		}
		return nil, failure
	}
	if t.pacer != nil {
		t.pacer.succeeded()
	}
	data, err = io.ReadAll(io.LimitReader(response.Body, limit+1))
	response.Body.Close()
	if err != nil {
		t.record(ctx, started, attempt, response.StatusCode, "read_error", nil)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &RequestError{Transient: true}
	}
	if int64(len(data)) > limit {
		t.record(ctx, started, attempt, response.StatusCode, "response_too_large", nil)
		return nil, fmt.Errorf("provider response exceeded size limit")
	}
	t.record(ctx, started, attempt, response.StatusCode, "response", data)
	return data, nil
}

type OpenAIText struct {
	transport transport
	model     string
}

func (p *OpenAIText) Info() Info {
	return p.transport.info("openai", p.model)
}
func (p *OpenAIText) GenerateJSON(ctx context.Context, request JSONRequest) (json.RawMessage, error) {
	ctx = operation(ctx, p.Info(), request.Task)
	if err := ValidateEffort("openai", p.model, request.Effort); err != nil {
		return nil, err
	}
	input, err := json.Marshal(request.Input)
	if err != nil {
		return nil, err
	}
	outputTokens, ceiling, err := p.transport.outputBudget(request, "openai", p.model, input)
	if err != nil {
		return nil, err
	}
	payload := map[string]any{"model": p.model, "instructions": request.Instructions, "input": string(input), "store": false, "max_output_tokens": outputTokens, "text": map[string]any{"format": map[string]any{"type": "json_schema", "name": request.Task, "schema": request.Schema, "strict": true}}}
	if request.Effort != "" && request.Effort != "default" {
		payload["reasoning"] = map[string]string{"effort": request.Effort}
	}
	return p.transport.postJSON(ctx, "/responses", payload, 2<<20, decodeOpenAIJSON, payload, "max_output_tokens", ceiling, request.Validate)
}

func decodeOpenAIJSON(data []byte) (json.RawMessage, error) {
	var response struct {
		Status            string `json:"status"`
		IncompleteDetails struct {
			Reason string `json:"reason"`
		} `json:"incomplete_details"`
		Output []struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"output"`
	}
	if json.Unmarshal(data, &response) != nil {
		return nil, ErrMalformed
	}
	if response.Status == "incomplete" && response.IncompleteDetails.Reason == "max_output_tokens" {
		return nil, &OutputLimitError{}
	}
	if response.Status == "incomplete" || response.Status == "failed" {
		return nil, ErrIncomplete
	}
	var output strings.Builder
	for _, item := range response.Output {
		for _, content := range item.Content {
			if content.Type == "refusal" {
				return nil, ErrRefusal
			}
			if content.Type == "output_text" {
				output.WriteString(content.Text)
			}
		}
	}
	value := json.RawMessage(output.String())
	if !json.Valid(value) {
		return nil, ErrMalformed
	}
	return value, nil
}

type CompatibleText struct {
	transport transport
	model     string
}

func (p *CompatibleText) Info() Info {
	return p.transport.info("openai-compatible", p.model)
}
func (p *CompatibleText) GenerateJSON(ctx context.Context, request JSONRequest) (json.RawMessage, error) {
	ctx = operation(ctx, p.Info(), request.Task)
	if err := ValidateEffort("openai-compatible", p.model, request.Effort); err != nil {
		return nil, err
	}
	input, err := json.Marshal(request.Input)
	if err != nil {
		return nil, err
	}
	payload := map[string]any{"model": p.model, "messages": []map[string]string{{"role": "system", "content": request.Instructions}, {"role": "user", "content": string(input)}}, "response_format": map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": request.Task, "schema": request.Schema, "strict": true}}}
	outputTokens, ceiling, err := p.transport.outputBudget(request, "openai-compatible", p.model, input)
	if err != nil {
		return nil, err
	}
	payload["max_tokens"] = outputTokens
	// This adapter always sends response_format.json_schema with strict=true.
	CompatibleRequestOptions(payload, p.transport.requestOptions, true)
	if request.Effort != "" && request.Effort != "default" {
		payload["reasoning"] = map[string]string{"effort": request.Effort}
	}
	return p.transport.postJSON(ctx, "/chat/completions", payload, 2<<20, decodeCompatibleJSON, payload, "max_tokens", ceiling, request.Validate)
}

func decodeCompatibleJSON(data []byte) (json.RawMessage, error) {
	var response struct {
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content string `json:"content"`
				Refusal string `json:"refusal"`
			} `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(data, &response) != nil || len(response.Choices) == 0 {
		return nil, ErrMalformed
	}
	choice := response.Choices[0]
	if choice.Message.Refusal != "" {
		return nil, ErrRefusal
	}
	if choice.FinishReason == "length" {
		return nil, &OutputLimitError{}
	}
	if choice.FinishReason == "content_filter" {
		return nil, ErrRefusal
	}
	if choice.FinishReason != "stop" && choice.FinishReason != "" {
		return nil, ErrIncomplete
	}
	value := json.RawMessage(choice.Message.Content)
	if !json.Valid(value) {
		return nil, ErrMalformed
	}
	return value, nil
}

type OpenAISpeech struct {
	transport transport
	model     string
}

func (p *OpenAISpeech) Info() Info {
	return p.transport.info("openai", p.model)
}
func (p *OpenAISpeech) Synthesize(ctx context.Context, request SpeechRequest) (Audio, error) {
	ctx = operation(ctx, p.Info(), "")
	payload := map[string]any{"model": p.model, "input": request.Text, "voice": request.Voice, "instructions": request.Instructions, "response_format": "pcm"}
	data, err := p.transport.post(ctx, "/audio/speech", payload, 16<<20)
	if err != nil {
		return Audio{}, err
	}
	if len(data) == 0 || len(data)%2 != 0 {
		return Audio{}, fmt.Errorf("provider returned invalid PCM audio")
	}
	return Audio{PCM: data, SampleRate: 24000, Channels: 1}, nil
}
