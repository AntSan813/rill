package providers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/usage"
)

var (
	ErrCredentialRejected = errors.New("the provider rejected this key")
	ErrCatalogUnavailable = errors.New("the provider model list is unavailable; check the key and endpoint or try again")
)

const (
	defaultPublicOrigin = "https://github.com/AntSan813/rill"
	catalogTTL          = time.Hour
	failedCatalogTTL    = time.Minute
)

func publicReferer() string {
	for _, key := range []string{"RILL_PUBLIC_ORIGIN", "FINALFM_PUBLIC_ORIGIN"} {
		if origin := strings.TrimRight(strings.TrimSpace(os.Getenv(key)), "/"); origin != "" {
			return origin
		}
	}
	return defaultPublicOrigin
}

type discoveredModel struct {
	selection           ModelSelection
	text                bool
	suggestedRate       *usage.Rate
	supportedParameters []string
	outputModalities    []string
	capabilitiesKnown   bool
	reasoning           *ModelReasoning
	maxOutputTokens     int
	contextLength       int
}

type catalogCacheEntry struct {
	identity  string
	checkedAt time.Time
	failed    bool
	models    []discoveredModel
}

func catalogIdentity(config Config, provider string) string {
	return domain.Hash(provider, providerAPIType(config, provider), providerEndpoint(config, provider), providerKey(config, provider))
}

// RefreshCatalog bounds each provider request independently; a slow endpoint
// cannot hold the adapter lock or discard the last successfully listed models.
func (r *Runtime) RefreshCatalog(ctx context.Context, force bool) {
	r.buildMu.Lock()
	config := r.config
	r.buildMu.Unlock()
	var wait sync.WaitGroup
	for _, provider := range providerIDs(config) {
		if !validProviderEndpoint(providerEndpoint(config, provider)) || providerKey(config, provider) == "" {
			continue
		}
		identity := catalogIdentity(config, provider)
		r.catalogMu.Lock()
		cached := r.catalogCache[provider]
		ttl := catalogTTL
		if cached.failed {
			ttl = failedCatalogTTL
		}
		fresh := cached.identity == identity && time.Since(cached.checkedAt) < ttl
		r.catalogMu.Unlock()
		if !force && fresh {
			continue
		}
		wait.Add(1)
		go func(provider, identity string) {
			defer wait.Done()
			models, err := r.listModels(ctx, config, provider)
			r.buildMu.Lock()
			defer r.buildMu.Unlock()
			if catalogIdentity(r.config, provider) != identity {
				return
			}
			r.catalogMu.Lock()
			defer r.catalogMu.Unlock()
			entry := r.catalogCache[provider]
			if entry.identity != identity {
				// Last-good prices/capabilities belong to this exact connection;
				// a failed replacement endpoint cannot inherit its predecessor.
				entry.models = nil
			}
			entry.identity, entry.checkedAt, entry.failed = identity, time.Now(), err != nil
			if err == nil {
				entry.models = models
			}
			r.catalogCache[provider] = entry
		}(provider, identity)
	}
	wait.Wait()
}

func (r *Runtime) discoveredModelsLocked(text bool) []ModelSelection {
	r.catalogMu.Lock()
	defer r.catalogMu.Unlock()
	result := []ModelSelection{}
	for _, provider := range providerIDs(r.config) {
		entry := r.catalogCache[provider]
		if entry.identity != catalogIdentity(r.config, provider) {
			continue
		}
		for _, model := range entry.models {
			if model.text == text && !containsCredential(r.config, model.selection.Model) && !containsCredential(r.serverConfig, model.selection.Model) {
				result = appendChoice(result, model.selection)
			}
		}
	}
	return result
}

func (r *Runtime) listModels(ctx context.Context, config Config, provider string) ([]discoveredModel, error) {
	endpoint, key := providerEndpoint(config, provider), providerKey(config, provider)
	apiType := providerAPIType(config, provider)
	if apiType == "" || !validProviderEndpoint(endpoint) || key == "" {
		return nil, ErrInvalidCredential
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	client := http.Client{Timeout: 10 * time.Second}
	if r.client != nil {
		client = *r.client
	}
	guarded, err := providerClient(config, provider, &client)
	if err != nil {
		return nil, ErrInvalidCredential
	}
	client = *guarded
	// A list redirect must never forward a pasted credential to another URL.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	models := []discoveredModel{}
	next := ""
	seenPages := map[string]bool{}
	listedCount, expectedCount := 0, -1
	// OpenRouter's all-modality list is still metadata only. Other compatible
	// servers keep their existing /models query contract.
	openRouter := apiType == "openai-compatible" && (provider == "openrouter" || strings.EqualFold(requestHost(endpoint), "openrouter.ai"))
	for page := 0; page < 20; page++ {
		requestURL, _ := url.Parse(strings.TrimRight(endpoint, "/") + "/models")
		query := requestURL.Query()
		if apiType == "gemini" {
			query.Set("pageSize", "1000")
			if next != "" {
				query.Set("pageToken", next)
			}
		} else if apiType == "anthropic" {
			query.Set("limit", "1000")
			if next != "" {
				query.Set("after_id", next)
			}
		} else if strings.HasPrefix(next, "offset:") {
			query.Set("offset", strings.TrimPrefix(next, "offset:"))
		} else if next != "" {
			query.Set("after", next)
		}
		if openRouter {
			query.Set("output_modalities", "all")
		}
		requestURL.RawQuery = query.Encode()
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL.String(), nil)
		if err != nil {
			return nil, ErrCatalogUnavailable
		}
		request.Header.Set("Accept", "application/json")
		if apiType == "openai-compatible" {
			request.Header.Set("HTTP-Referer", publicReferer())
			request.Header.Set("X-Title", "Rill")
		}
		switch apiType {
		case "gemini":
			request.Header.Set("x-goog-api-key", key)
		case "anthropic":
			request.Header.Set("x-api-key", key)
			request.Header.Set("anthropic-version", "2023-06-01")
		default:
			if key != "" {
				request.Header.Set("Authorization", "Bearer "+key)
			}
		}
		response, err := client.Do(request)
		if err != nil {
			return nil, ErrCatalogUnavailable
		}
		if response.StatusCode != http.StatusOK {
			response.Body.Close()
			if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
				return nil, ErrCredentialRejected
			}
			return nil, ErrCatalogUnavailable
		}
		data, err := io.ReadAll(io.LimitReader(response.Body, (8<<20)+1))
		response.Body.Close()
		if err != nil || len(data) > 8<<20 {
			return nil, ErrCatalogUnavailable
		}
		if apiType == "openai-compatible" {
			var envelope struct {
				Data  []json.RawMessage `json:"data"`
				Total *int              `json:"total_count"`
			}
			if json.Unmarshal(data, &envelope) != nil {
				return nil, ErrCatalogUnavailable
			}
			listedCount += len(envelope.Data)
			if envelope.Total != nil {
				if *envelope.Total < 0 || *envelope.Total > 5000 || expectedCount >= 0 && expectedCount != *envelope.Total {
					return nil, ErrCatalogUnavailable
				}
				expectedCount = *envelope.Total
			}
		}
		var listed []discoveredModel
		listed, next, err = decodeModels(apiType, data)
		if err != nil {
			return nil, ErrCatalogUnavailable
		}
		if strings.HasPrefix(next, "link:") {
			next, err = catalogPageOffset(requestURL, strings.TrimPrefix(next, "link:"))
			if err != nil {
				return nil, ErrCatalogUnavailable
			}
		}
		for _, model := range listed {
			model.selection.Provider = provider
			if !containsCredential(config, model.selection.Model) && !containsCredential(r.serverConfig, model.selection.Model) {
				models = append(models, model)
			}
		}
		if len(models) > 5000 {
			return nil, ErrCatalogUnavailable
		}
		if next == "" {
			if expectedCount >= 0 && listedCount != expectedCount {
				return nil, ErrCatalogUnavailable
			}
			sort.Slice(models, func(i, j int) bool { return models[i].selection.Model < models[j].selection.Model })
			return models, nil
		}
		if seenPages[next] {
			return nil, ErrCatalogUnavailable
		}
		seenPages[next] = true
	}
	return nil, ErrCatalogUnavailable
}

var openAIReasoningModel = regexp.MustCompile(`^o[0-9]+(?:-|$)`)

func openAITextModel(id string) bool {
	if !strings.HasPrefix(id, "gpt-") && !strings.HasPrefix(id, "chatgpt-") && !openAIReasoningModel.MatchString(id) {
		return false
	}
	for _, excluded := range []string{"audio", "realtime", "transcri", "tts", "image", "embedding", "moderation", "search"} {
		if strings.Contains(id, excluded) {
			return false
		}
	}
	return true
}

func decodeModels(provider string, data []byte) ([]discoveredModel, string, error) {
	models := []discoveredModel{}
	add := func(id string, text bool) {
		if provider == "gemini" && (!validGeminiModel(id) || !strings.HasPrefix(id, "gemini-") || !text && !strings.Contains(id, "tts")) {
			return
		}
		selection := ModelSelection{Provider: provider, Model: id}
		if validModelSelection(selection, text) {
			models = append(models, discoveredModel{selection: selection, text: text})
		}
	}
	if provider == "gemini" {
		var value struct {
			Models []struct {
				Name             string   `json:"name"`
				Supported        []string `json:"supportedGenerationMethods"`
				OutputTokenLimit int      `json:"outputTokenLimit"`
			} `json:"models"`
			Next string `json:"nextPageToken"`
		}
		if json.Unmarshal(data, &value) != nil || value.Models == nil {
			return nil, "", ErrCatalogUnavailable
		}
		for _, model := range value.Models {
			generateContent := false
			for _, method := range model.Supported {
				generateContent = generateContent || method == "generateContent"
			}
			if !generateContent {
				continue
			}
			id := strings.TrimPrefix(model.Name, "models/")
			speech := strings.Contains(id, "tts")
			if !speech && (strings.Contains(id, "image") || strings.Contains(id, "native-audio")) {
				continue
			}
			add(id, !speech)
			if len(models) != 0 && models[len(models)-1].selection.Model == id {
				models[len(models)-1].maxOutputTokens = max(0, model.OutputTokenLimit)
			}
		}
		return models, value.Next, nil
	}
	var value struct {
		Data []struct {
			ID                  string          `json:"id"`
			Pricing             json.RawMessage `json:"pricing"`
			SupportedParameters []string        `json:"supported_parameters"`
			Architecture        struct {
				OutputModalities []string `json:"output_modalities"`
			} `json:"architecture"`
			Reasoning     json.RawMessage `json:"reasoning"`
			ContextLength int             `json:"context_length"`
			TopProvider   struct {
				ContextLength       int `json:"context_length"`
				MaxCompletionTokens int `json:"max_completion_tokens"`
			} `json:"top_provider"`
		} `json:"data"`
		More  bool   `json:"has_more"`
		Last  string `json:"last_id"`
		Links struct {
			Next string `json:"next"`
		} `json:"links"`
	}
	if json.Unmarshal(data, &value) != nil || value.Data == nil {
		return nil, "", ErrCatalogUnavailable
	}
	for _, model := range value.Data {
		switch provider {
		case "anthropic":
			if strings.HasPrefix(model.ID, "claude-") {
				add(model.ID, true)
			}
		case "openai":
			if openAITextModel(model.ID) {
				add(model.ID, true)
			} else if strings.HasPrefix(model.ID, "tts-") || strings.HasSuffix(model.ID, "-tts") {
				add(model.ID, false)
			}
		case "openai-compatible":
			add(model.ID, true)
			if len(models) != 0 && models[len(models)-1].selection.Model == model.ID {
				entry := &models[len(models)-1]
				entry.supportedParameters = safeMetadataValues(model.SupportedParameters)
				entry.outputModalities = safeMetadataValues(model.Architecture.OutputModalities)
				entry.capabilitiesKnown = model.SupportedParameters != nil || model.Architecture.OutputModalities != nil
				entry.reasoning = decodeModelReasoning(model.Reasoning)
				entry.suggestedRate = catalogSuggestedRate(model.Pricing)
				entry.maxOutputTokens = max(0, model.TopProvider.MaxCompletionTokens)
				entry.contextLength = positiveMinimum(model.ContextLength, model.TopProvider.ContextLength)
			}
		}
	}
	if value.Links.Next != "" {
		return models, "link:" + value.Links.Next, nil
	}
	if value.More {
		if value.Last == "" && len(value.Data) != 0 {
			value.Last = value.Data[len(value.Data)-1].ID
		}
		if value.Last == "" {
			return nil, "", ErrCatalogUnavailable
		}
		return models, value.Last, nil
	}
	return models, "", nil
}

func requestHost(endpoint string) string {
	value, _ := url.Parse(endpoint)
	if value == nil {
		return ""
	}
	return value.Hostname()
}

// Never follow a provider-supplied URL with credentials. Extract only the
// documented bounded offset, retaining the configured origin and models path.
func catalogPageOffset(current *url.URL, raw string) (string, error) {
	link, err := url.Parse(raw)
	if err != nil || link.User != nil || link.Fragment != "" {
		return "", ErrCatalogUnavailable
	}
	link = current.ResolveReference(link)
	if link.Scheme != current.Scheme || link.Host != current.Host || link.Path != current.Path {
		return "", ErrCatalogUnavailable
	}
	offset, err := strconv.Atoi(link.Query().Get("offset"))
	if err != nil || offset <= 0 || offset > 5000 {
		return "", ErrCatalogUnavailable
	}
	return "offset:" + strconv.Itoa(offset), nil
}

func (r *Runtime) ValidateProvider(value ProviderDefinition) error {
	entry := ProviderEntry{Definition: &value}
	r.buildMu.Lock()
	config := r.config
	r.buildMu.Unlock()
	if err := validateEntries(config, map[string]ProviderEntry{value.ID: entry}); err != nil {
		return err
	}
	config = ConfigWithEntries(config, map[string]ProviderEntry{value.ID: entry})
	if containsCredential(config, value.BaseURL) || containsCredential(config, value.Name) || containsCredential(config, value.ID) {
		return ErrInvalidCredential
	}
	candidate := &Runtime{config: config}
	active := r.Current()
	for _, provider := range append([]TextProvider{active.Text}, activeRoleProviders(active)...) {
		selection := Selection(provider.Info())
		if selection.Provider == value.ID && candidate.readiness(selection, true) != "" {
			return ErrUnsupportedModel
		}
	}
	speech := Selection(active.Speech.Info())
	if speech.Provider == value.ID && candidate.readiness(speech, false) != "" {
		return ErrUnsupportedModel
	}
	return nil
}
func activeRoleProviders(snapshot Snapshot) []TextProvider {
	result := make([]TextProvider, 0, len(snapshot.Roles))
	for _, provider := range snapshot.Roles {
		result = append(result, provider)
	}
	return result
}
