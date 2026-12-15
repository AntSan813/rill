// Package api exposes the local prototype without coupling HTTP to vendor APIs.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/AntSan813/rill/internal/acquisition"
	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/feeds"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

type Server struct {
	Store                        *store.Store
	Producer                     *editorial.Producer
	Audio                        *audio.Manager
	Feeds                        []feeds.Feed
	FeedClient                   feeds.Client
	DynamicSources               bool
	Connectors                   acquisition.Registry
	AllowedOrigins               []string
	AllowedHosts                 []string
	Now                          func() time.Time
	Logger                       *slog.Logger
	WebDir                       string
	PublicContact                string
	Auth                         *auth.Service
	Production                   *usage.Gate
	Models                       *providers.Runtime
	Workflows                    workflowStarter
	ready                        atomic.Bool
	draining                     atomic.Bool
	refreshMu                    sync.Mutex
	refreshSourceCursor          string
	newsMu                       sync.RWMutex
	newsCycleMu                  sync.Mutex
	news                         NewsStatus
	settingsMu                   sync.Mutex
	telemetryLimits              auth.RequestLimiter
	previewMu                    sync.Mutex
	previews                     map[string]*sourcePreviewState
	captureStats                 sourceCaptureStatsCache
	newsWake                     chan struct{}
	stationMu                    sync.Mutex
	stationProducers             map[string]*editorial.Producer
	creatorGenerationMu          sync.Mutex
	developerPreparationCycleMu  sync.Mutex
	developerPreparationMu       sync.Mutex
	developerPreparationCancel   context.CancelFunc
	developerPreparationIdentity string
	developerPreparationContext  context.Context
	developerPreparationWake     chan struct{}
}

// clientRoute reports whether a GET path names a browser route rather than a
// built file, so deep links and refreshes load the app shell. Missing paths
// with a file extension stay 404s instead of returning HTML for an asset.
func (s *Server) clientRoute(urlPath string) bool {
	name := path.Clean("/" + urlPath)
	if info, err := os.Stat(filepath.Join(s.WebDir, filepath.FromSlash(name))); err == nil && !info.IsDir() {
		return false
	}
	return path.Ext(name) == ""
}

func (s *Server) publicContact() string {
	if value := strings.TrimSpace(s.PublicContact); value != "" {
		return value
	}
	for _, key := range []string{"RILL_PUBLIC_CONTACT", "FINALFM_PUBLIC_CONTACT"} {
		if value := strings.TrimSpace(os.Getenv(key)); value != "" {
			return value
		}
	}
	return strings.TrimSpace(publicContent.Contact)
}

func (s *Server) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		if s.WebDir != "" {
			s.serveWebShell(w, r)
			return
		}
		if s.Auth != nil {
			writeJSON(w, 200, map[string]any{"name": "FinalFM", "api": "/v1", "sign_in": "/v1/auth/session"})
			return
		}
		writeJSON(w, 200, map[string]any{"name": "FinalFM", "channel": s.Producer.SnapshotChannel(), "api": "/v1", "frontend": "Run npm run build to serve the Studio interface here"})
	})
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, map[string]string{"status": "ok"}) })
	mux.HandleFunc("GET /health/ready", s.readiness)
	mux.HandleFunc("GET /health/workflows", s.workflowHealth)
	mux.HandleFunc("GET /v1/auth/session", s.authSession)
	mux.HandleFunc("GET /v1/admin/production", s.productionStatus)
	mux.HandleFunc("PATCH /v1/admin/production", s.updateProduction)
	mux.HandleFunc("POST /v1/admin/production/operations/{operation}/retry", s.retryProductionWorkflow)
	mux.HandleFunc("GET /v1/channels/{id}/production", s.stationProductionStatus)
	mux.HandleFunc("GET /v1/me/production-budget", s.ownProductionBudget)
	mux.HandleFunc("PATCH /v1/me/production-budget", s.updateOwnProductionBudget)
	mux.HandleFunc("PATCH /v1/channels/{id}/production-budget", s.updateStationProductionBudget)
	mux.HandleFunc("POST /v1/auth/exchange", s.exchangeLogin)
	mux.HandleFunc("POST /v1/auth/logout", s.logout)
	s.registerAccountRoutes(mux)
	s.registerModelSettingsRoutes(mux)
	s.registerAdvertisingRoutes(mux)
	s.registerPublicListeningRoutes(mux)
	s.registerFullerEvidenceRoutes(mux)
	mux.HandleFunc("GET /v1/admin/sources/capture-stats", s.sourceCaptureStats)
	s.registerDeveloperRoutes(mux)
	if s.Auth != nil {
		mux.HandleFunc("POST /v1/admin/accounts/{id}/revoke", s.revokeAccount)
	}
	mux.HandleFunc("GET /v1/capabilities", s.capabilities)
	mux.HandleFunc("GET /v1/channels", s.channels)
	mux.HandleFunc("POST /v1/channels", s.createChannel)
	mux.HandleFunc("GET /v1/channels/{id}", s.channel)
	mux.HandleFunc("PATCH /v1/channels/{id}", s.updateChannel)
	mux.HandleFunc("DELETE /v1/channels/{id}", s.deleteChannel)
	mux.HandleFunc("GET /v1/channels/{id}/options", s.channelOptions)
	mux.HandleFunc("GET /v1/voices", s.voices)
	mux.HandleFunc("GET /v1/usage", s.usage)
	mux.HandleFunc("GET /v1/settings/pricing", s.pricing)
	mux.HandleFunc("PATCH /v1/settings/pricing", s.updatePricing)
	mux.HandleFunc("PATCH /v1/channels/{id}/hosts", s.updateHosts)
	mux.HandleFunc("PATCH /v1/channels/{id}/curation", s.updateCuration)
	mux.HandleFunc("GET /v1/channels/{id}/curation-preview", s.curationPreview)
	mux.HandleFunc("POST /v1/channels/{id}/voice-auditions", s.audition)
	mux.HandleFunc("GET /v1/voice-auditions/{id}/audio", s.auditionAudio)
	mux.HandleFunc("GET /v1/sources", s.sources)
	mux.HandleFunc("GET /v1/sources/options", s.sourceOptions)
	mux.HandleFunc("GET /v1/sources/activity", s.sourceActivity)
	mux.HandleFunc("POST /v1/sources", s.saveSource)
	mux.HandleFunc("PATCH /v1/sources/{id}", s.saveSource)
	mux.HandleFunc("PUT /v1/sources/{source}/topics/{topic}", s.saveConnection)
	mux.HandleFunc("GET /v1/topics", s.topics)
	mux.HandleFunc("POST /v1/admin/sources", s.saveSource)
	mux.HandleFunc("PATCH /v1/admin/sources/{id}", s.saveSource)
	mux.HandleFunc("POST /v1/admin/topics", s.saveTopic)
	mux.HandleFunc("PATCH /v1/admin/topics/{id}", s.saveTopic)
	mux.HandleFunc("PUT /v1/admin/topics/{topic}/sources/{source}", s.saveConnection)
	mux.HandleFunc("GET /v1/admin/pipeline", s.pipeline)
	mux.HandleFunc("GET /v1/admin/pipeline/flow", s.pipelineFlow)
	mux.HandleFunc("GET /v1/admin/pipeline/lineage", s.pipelineLineage)
	mux.HandleFunc("GET /v1/admin/pipeline/nodes/{kind}/{id}", s.pipelineNode)
	mux.HandleFunc("GET /v1/admin/fetches/{id}", s.fetchDetail)
	mux.HandleFunc("GET /v1/admin/reports/{id}", s.listenerReport)
	mux.HandleFunc("GET /v1/news/status", s.newsStatus)
	mux.HandleFunc("POST /v1/sources/refresh", s.refresh)
	mux.HandleFunc("POST /v1/sources/import", s.importSources)
	mux.HandleFunc("GET /v1/stories", s.stories)
	mux.HandleFunc("GET /v1/stories/{id}", s.story)
	mux.HandleFunc("PATCH /v1/stories/{id}/editorial", s.editorial)
	mux.HandleFunc("POST /v1/channels/{id}/produce", s.produce)
	mux.HandleFunc("GET /v1/channels/{id}/show", s.latestShow)
	mux.HandleFunc("POST /v1/channels/{id}/transitions/{from}/{to}/{variant}/audio", s.renderTransition)
	mux.HandleFunc("GET /v1/channels/{id}/transitions/{from}/{to}/{variant}/audio", s.transitionAudio)
	mux.HandleFunc("GET /v1/shows/{id}", s.show)
	mux.HandleFunc("GET /v1/segments/{id}", s.segment)
	mux.HandleFunc("POST /v1/segments/{id}/audio", s.renderSegment)
	mux.HandleFunc("GET /v1/segments/{id}/audio", s.segmentAudio)
	mux.HandleFunc("GET /v1/segments/{id}/voice-map", s.segmentVoiceMap)
	mux.HandleFunc("POST /v1/shows/{id}/audio", s.renderShow)
	mux.HandleFunc("GET /v1/shows/{id}/audio", s.showAudio)
	mux.HandleFunc("POST /v1/shows/{id}/bridges/{position}/audio", s.renderBridge)
	mux.HandleFunc("GET /v1/shows/{id}/bridges/{position}/audio", s.bridgeAudio)
	mux.HandleFunc("POST /v1/listeners/{id}/completed", s.completed)
	mux.HandleFunc("GET /v1/listeners/{id}/history", s.history)
	mux.HandleFunc("GET /v1/listeners/{id}/completions", s.exactCompletions)
	mux.HandleFunc("GET /v1/listeners/{id}/stations/{station}/selection", s.stationSelection)
	mux.HandleFunc("POST /v1/listeners/{id}/stations/{station}/selection", s.stationSelection)
	mux.HandleFunc("POST /v1/listeners/{id}/stations/{station}/prepare", s.prepareStationSelection)
	mux.HandleFunc("GET /v1/listeners/{id}/stations/{station}/preparations/{operation}", s.stationPreparationStatus)
	mux.HandleFunc("GET /v1/listeners/{id}/stations/{station}/segments/{segment}/coverage", s.exactStationCoverage)
	s.registerListenerRoutes(mux)
	s.registerOnboardingRoutes(mux)
	s.registerStorylineRoutes(mux)
	s.registerCreatorRoutes(mux)
	s.registerCreatorMachineRoutes(mux)
	s.registerCreatorGenerationRoutes(mux)
	s.registerStationAssistantRoutes(mux)
	s.registerProducerBriefRoutes(mux)
	s.registerStationReadinessRoutes(mux)
	s.registerAgentStationRoutes(mux)
	s.registerFeedbackRoutes(mux)
	s.registerReportRoutes(mux)
	s.registerInsightMetricRoutes(mux)
	s.registerInsightAnnotationRoutes(mux)
	if s.WebDir != "" {
		files := http.FileServer(http.Dir(s.WebDir))
		mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/v1/") {
				apiError(w, 404, "not_found", "The requested resource does not exist")
				return
			}
			if s.clientRoute(r.URL.Path) {
				s.serveWebShell(w, r)
				return
			}
			files.ServeHTTP(w, r)
		})
	}
	protected := s.invitedAccess(mux)
	transport := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.URL.Path == "/health/ready" {
			s.readiness(w, r)
			return
		}
		if s.draining.Load() && r.URL.Path != "/health" {
			w.Header().Set("Retry-After", "1")
			apiError(w, http.StatusServiceUnavailable, "draining", "The service is restarting. Try again shortly.")
			return
		}
		if strings.HasPrefix(r.URL.Path, "/v1/") {
			w.Header().Set("Cache-Control", "private, no-store")
		}
		if s.Auth == nil && !auth.IsOperator(r.Context()) && !s.validLocalHost(r.Host) {
			apiError(w, 403, "host_not_allowed", "This host is not allowed")
			return
		}
		origin := r.Header.Get("Origin")
		if origin != "" && !auth.IsOperator(r.Context()) {
			allowed := s.Auth != nil && s.Auth.ValidOrigin(r)
			if s.Auth == nil {
				allowed = origin == "http://"+r.Host && (strings.HasPrefix(r.Host, "127.0.0.1:") || strings.HasPrefix(r.Host, "localhost:") || strings.HasPrefix(r.Host, "[::1]:"))
				for _, candidate := range s.AllowedOrigins {
					if candidate == origin {
						allowed = true
						break
					}
				}
			}
			if !allowed {
				apiError(w, 403, "origin_not_allowed", "This origin is not allowed")
				return
			}
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Methods", "GET, HEAD, POST, PUT, PATCH, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-FinalFM-Listener, X-FinalFM-Admin")
			w.Header().Set("Access-Control-Expose-Headers", "Content-Location, X-Request-ID")
			if s.Auth != nil {
				w.Header().Set("Access-Control-Allow-Credentials", "true")
				w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
			}
		}
		if r.Method == "OPTIONS" {
			w.WriteHeader(204)
			return
		}
		protected.ServeHTTP(w, r)
	})
	return s.observeRequests(mux, s.operatorAccess(transport))
}

func splitHostHeader(raw string) (host, port string, ok bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, " \t\r\n/@?\\") {
		return "", "", false
	}
	if strings.HasPrefix(raw, "[") {
		if strings.HasSuffix(raw, "]") {
			inner := raw[1 : len(raw)-1]
			if net.ParseIP(inner) == nil {
				return "", "", false
			}
			return inner, "", true
		}
		h, p, err := net.SplitHostPort(raw)
		if err != nil || net.ParseIP(h) == nil || !validPortNumber(p) {
			return "", "", false
		}
		return h, p, true
	}
	if strings.Contains(raw, ":") {
		h, p, err := net.SplitHostPort(raw)
		if err != nil || h == "" || !validPortNumber(p) {
			return "", "", false
		}
		return h, p, true
	}
	return raw, "", true
}

func validPortNumber(p string) bool {
	n, err := strconv.Atoi(p)
	return err == nil && n >= 1 && n <= 65535
}

// validLocalHost blocks DNS-rebinding Host headers on unauthenticated local-mode
// requests (including same-origin GETs that omit an Origin header).
func (s *Server) validLocalHost(raw string) bool {
	host, port, ok := splitHostHeader(raw)
	if !ok {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return true
	}
	for _, allowed := range s.AllowedHosts {
		ah, ap, aok := splitHostHeader(allowed)
		if !aok {
			continue
		}
		if strings.EqualFold(host, ah) && (ap == "" || ap == port) {
			return true
		}
	}
	for _, origin := range s.AllowedOrigins {
		u, err := url.Parse(strings.TrimSpace(origin))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
			continue
		}
		if strings.EqualFold(host, u.Hostname()) {
			return true
		}
	}
	return false
}
func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}
func apiError(w http.ResponseWriter, status int, code, message string) {
	body := map[string]string{"error": code, "message": message}
	if observation, ok := w.(interface {
		diagnosticReference() string
		diagnosticCode(string)
	}); ok {
		observation.diagnosticCode(code)
		body["request_id"] = observation.diagnosticReference()
	}
	writeJSON(w, status, body)
}
func (s *Server) fail(w http.ResponseWriter, err error) {
	if blocked, ok := usage.Blocked(err); ok {
		if blocked.Code == "plan_required" {
			planRequired(w, plans.NewProduction)
			return
		}
		status := http.StatusConflict
		if blocked.Code == "generation_busy" {
			status = http.StatusServiceUnavailable
		} else if blocked.Code == "allowance_exhausted" || blocked.Code == "platform_cap" || blocked.Code == "owner_budget_exhausted" || blocked.Code == "station_budget_exhausted" || blocked.Code == "shared_budget_exhausted" {
			status = http.StatusTooManyRequests
		}
		apiError(w, status, blocked.Code, blocked.Message)
		return
	}
	switch {
	case errors.Is(err, store.ErrNotFound):
		apiError(w, 404, "not_found", "The requested resource does not exist")
	case errors.Is(err, audio.ErrNotReady):
		apiError(w, 409, "audio_not_ready", "Render this recording with POST before playing it")
	case errors.Is(err, providers.ErrUnavailable):
		apiError(w, 503, "speech_unavailable", "Configure a speech provider to render recorded audio")
	case errors.Is(err, providers.ErrVoiceIncompatible):
		apiError(w, 409, "voice_incompatible", "This publication's saved voices are unavailable from the selected speech provider. Choose a compatible provider to prepare its recording.")
	case providers.IsTransient(err):
		w.Header().Set("Retry-After", strconv.Itoa(max(1, providers.RetryAfterSeconds(err))))
		apiError(w, 503, "provider_busy", "The generation service is temporarily busy. Try again shortly.")
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		apiError(w, 504, "request_timeout", "The operation did not finish in time")
	default:
		var rejection providers.Rejection
		if observation, ok := w.(interface{ diagnosticCause(string) }); ok && errors.As(err, &rejection) {
			observation.diagnosticCause(string(rejection))
		}
		apiError(w, 500, "operation_failed", "The operation failed. Use the request reference when reporting the problem.")
	}
}
func decode(w http.ResponseWriter, r *http.Request, value any) bool {
	typeName, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || typeName != "application/json" {
		apiError(w, 415, "json_required", "Send Content-Type: application/json")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(value); err != nil {
		apiError(w, 400, "invalid_json", "The request body is not valid for this operation")
		return false
	}
	var extra any
	if err = decoder.Decode(&extra); err != io.EOF {
		apiError(w, 400, "invalid_json", "Send exactly one JSON object")
		return false
	}
	return true
}
