package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"flag"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/AntSan813/rill/internal/api"
	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/background"
	"github.com/AntSan813/rill/internal/config"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/feeds"
	accountmail "github.com/AntSan813/rill/internal/mail"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
	"github.com/AntSan813/rill/internal/workflows"
	"go.temporal.io/sdk/worker"
)

func main() {
	os.Exit(runMain())
}

// Return through the owned lifecycle before setting the process exit status.
func runMain() int {
	addr := flag.String("addr", "127.0.0.1:8768", "listen address; use 0.0.0.0:8768 for LAN access")
	operatorSocket := flag.String("operator-socket", "", "optional Linux Unix socket for SSH operator access; disabled by default")
	operatorGroup := flag.String("operator-group", "rill-operator", "filesystem credential group for the operator socket")
	dataDir := flag.String("data", "data", "local SQLite and recording directory")
	feedFile := flag.String("feeds", "", "optional JSON file with feed name/url objects")
	seed := flag.String("seed", "", "optional JSON file containing an articles array")
	channelFile := flag.String("channel", "", "optional channel JSON with labels, hosts and provider voice IDs")
	webDir := flag.String("web", "frontend/dist", "built frontend directory; empty disables static serving")
	envFile := flag.String("env", ".env", "local environment file; process variables take precedence; empty disables loading")
	checkConfig := flag.Bool("check-config", false, "validate provider configuration without API calls or starting the server")
	healthcheck := flag.Bool("healthcheck", false, "probe HTTP liveness against -addr /health and exit 0 if healthy")
	accessMode := flag.String("access-mode", "local", "local trusts prototype headers; invited requires authenticated account sessions")
	publicOrigin := flag.String("public-origin", "", "exact HTTPS app origin required for invited account access")
	production := flag.Bool("production", false, "refuse startup unless invited account access and HTTPS public origin are configured")
	productionControls := flag.Bool("production-controls", false, "enforce operator attempt allowances in local mode; always enforced in invited mode")
	drainTimeout := flag.Duration("drain-timeout", workflows.DefaultWorkerStopTimeout, "maximum shutdown drain including background stop, HTTP requests and recording jobs")
	refreshInterval := flag.Duration("refresh-interval", 2*time.Minute, "automatic source check interval; 0 disables the news worker")
	articleHostInterval := flag.Duration("article-host-interval", feeds.FullerEvidenceHostInterval, "minimum interval between article requests to the same host")
	articleCaptureTimeout := flag.Duration("article-capture-timeout", feeds.FullerEvidenceRefreshTimeout, "shared article capture time budget per refresh")
	articleCaptureRequests := flag.Int("article-capture-requests", feeds.FullerEvidenceRequestsPerRefresh, "maximum article requests per refresh, including redirects")
	flag.Parse()
	if *healthcheck {
		return runHealthcheck(*addr)
	}
	var logHandler slog.Handler = slog.NewTextHandler(os.Stderr, nil)
	if *production {
		logHandler = slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{ReplaceAttr: func(_ []string, attr slog.Attr) slog.Attr {
			switch attr.Key {
			case slog.LevelKey:
				attr.Key = "severity"
				if attr.Value.String() == "WARN" {
					attr.Value = slog.StringValue("WARNING")
				}
			case slog.MessageKey:
				attr.Key = "message"
			}
			return attr
		}})
	}
	logger := slog.New(logHandler)
	slog.SetDefault(logger)
	if *drainTimeout <= 0 {
		logger.Error("drain timeout must be positive")
		os.Exit(1)
	}
	if *articleHostInterval <= 0 || *articleCaptureTimeout <= 0 || *articleCaptureTimeout > 20*time.Second || *articleCaptureRequests <= 0 {
		logger.Error("article capture requires a positive host interval and request cap, and a positive time budget of at most 20 seconds")
		os.Exit(1)
	}
	if err := auth.ValidateMode(*accessMode, *publicOrigin, *production); err != nil {
		logger.Error("access configuration", "error", err)
		os.Exit(1)
	}
	optionalEnv := true
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "env" {
			optionalEnv = false
		}
	})
	if err := config.LoadEnvFile(*envFile, optionalEnv); err != nil {
		logger.Error("environment configuration", "error", err)
		os.Exit(1)
	}
	mailSender, err := accountmail.FromEnv()
	if err != nil {
		logger.Error("account email configuration", "error", err)
		os.Exit(1)
	}
	workflowConfig, err := workflows.ConfigFromEnv()
	if err != nil {
		logger.Error("workflow configuration", "error", err)
		os.Exit(1)
	}
	host, _, err := net.SplitHostPort(*addr)
	if err != nil {
		logger.Error("invalid listen address")
		os.Exit(1)
	}
	ip := net.ParseIP(host)
	if host != "localhost" && (ip == nil || (!ip.IsLoopback() && !ip.IsPrivate() && !ip.IsUnspecified())) {
		logger.Error("use a loopback, private LAN or unspecified listen address")
		os.Exit(1)
	}
	providerConfig := providers.ConfigFromEnv()
	registry := providers.NewRegistry()
	if *checkConfig {
		text, speech, err := registry.Build(providerConfig, nil)
		if err != nil {
			logger.Error("provider configuration", "error", err)
			os.Exit(1)
		}
		json.NewEncoder(os.Stdout).Encode(map[string]any{"text": text.Info(), "speech": speech.Info(), "workflows": workflows.Status{Enabled: workflowConfig.Enabled}})
		return 0
	}
	var operatorListener net.Listener
	if *operatorSocket != "" {
		group, err := user.LookupGroup(*operatorGroup)
		if err != nil {
			logger.Error("operator group unavailable", "error", err)
			os.Exit(1)
		}
		gid, err := strconv.Atoi(group.Gid)
		if err == nil {
			operatorListener, err = auth.ListenOperator(*operatorSocket, gid)
		}
		if err != nil {
			logger.Error("operator socket refused", "error", err)
			os.Exit(1)
		}
		defer operatorListener.Close()
	}
	db, err := store.OpenApplication(filepath.Join(*dataDir, "finalfm.sqlite"))
	if err != nil {
		logger.Error("open database", "error", err)
		os.Exit(1)
	}
	defer db.Close()
	var admission *usage.Gate
	if *accessMode == "invited" || *productionControls {
		admission = &usage.Gate{Repository: db, RequireAccount: *accessMode == "invited"}
	}
	models, err := loadModelRuntime(context.Background(), db, registry, providerConfig, nil, admission, time.Now().UTC())
	if err != nil {
		logger.Error("saved production model configuration", "error", err)
		os.Exit(1)
	}
	text, speech := models.Current().Text, models.Current().Speech
	sources := feeds.Defaults()
	if *feedFile != "" {
		raw, err := os.ReadFile(*feedFile)
		if err != nil || json.Unmarshal(raw, &sources) != nil {
			logger.Error("invalid feed configuration")
			os.Exit(1)
		}
	}
	if err = api.ValidateFeeds(sources); err != nil {
		logger.Error("invalid feeds", "error", err)
		os.Exit(1)
	}
	var seedArticles []domain.Article
	if *seed != "" {
		raw, err := os.ReadFile(*seed)
		if err != nil {
			logger.Error("invalid seed file")
			os.Exit(1)
		}
		seedArticles, err = parseSeedArticles(raw, time.Now().UTC())
		if err != nil {
			logger.Error("invalid seed file")
			os.Exit(1)
		}
	}
	channel := domain.DefaultChannel()
	if speech.Info().Name == "gemini" {
		channel.Hosts[0].Voice = "Sulafat"
		channel.Hosts[1].Voice = "Puck"
	}
	if *channelFile != "" {
		raw, err := os.ReadFile(*channelFile)
		if err != nil || json.Unmarshal(raw, &channel) != nil {
			logger.Error("invalid channel configuration")
			os.Exit(1)
		}
	}
	if channel.ID == "" || channel.Name == "" || len(channel.Labels) == 0 || len(channel.Hosts) < 2 {
		logger.Error("channel requires an ID, name, labels and at least two hosts")
		os.Exit(1)
	}
	if !channel.CurationSettings().Valid() {
		logger.Error("invalid station curation settings")
		os.Exit(1)
	}
	seenHosts := map[string]bool{}
	for _, host := range channel.Hosts {
		if host.ID == "" || host.Name == "" || host.Voice == "" || seenHosts[host.ID] {
			logger.Error("hosts need unique IDs, names and voice IDs")
			os.Exit(1)
		}
		seenHosts[host.ID] = true
	}
	channel, err = db.EnsureChannel(context.Background(), channel)
	if err != nil {
		logger.Error("load station settings", "error", err)
		os.Exit(1)
	}
	if err = db.EnsureCatalog(context.Background(), sources, max(1, int(refreshInterval.Minutes())), time.Now().UTC()); err != nil {
		logger.Error("initialize curation catalog", "error", err)
		os.Exit(1)
	}
	channel, err = db.Channel(context.Background(), channel.ID)
	if err != nil {
		logger.Error("load station topics", "error", err)
		os.Exit(1)
	}
	feedClient := feeds.Client{MaxItems: feeds.DefaultMaxItems, ArticleLimits: feeds.FullerEvidenceLimits{HostInterval: *articleHostInterval, RefreshTimeout: *articleCaptureTimeout, MaxRequests: *articleCaptureRequests}, ArticleRetries: db}
	producer := &editorial.Producer{Store: db, Text: text, Models: models, Memory: editorial.LocalMemory{Reader: db}, Channel: channel, Admission: admission, Articles: &feeds.ArticlePreparation{Client: feedClient}}
	db.SetStoryMatcher(editorial.NewStoryMatcher(db, producer.MatcherProvider, admission), channel.ID)
	configureStoryJudge(producer)
	producer.Observe = func(event domain.PipelineEvent) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := db.RecordPipelineEvent(ctx, event); err != nil {
			logger.Error("record producer activity", "error", err)
		}
	}
	origins := []string{"http://localhost:5179", "http://127.0.0.1:5179", "http://localhost:5173", "http://127.0.0.1:5173"}
	if value := os.Getenv("FINALFM_ALLOWED_ORIGINS"); value != "" {
		origins = splitCSV(value)
	}
	allowedHosts := localAllowedHosts(host, os.Getenv("FINALFM_ALLOWED_HOSTS"), os.Getenv("RILL_PUBLIC_ORIGIN"), os.Getenv("FINALFM_PUBLIC_ORIGIN"))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	processID := rand.Text()
	audioCtx, abortAudio := context.WithCancel(context.Background())
	defer abortAudio()
	service := &api.Server{Store: db, Producer: producer, Audio: &audio.Manager{Dir: filepath.Join(*dataDir, "audio"), Speech: speech, Models: models, Context: audioCtx, Admission: admission, Claims: db, ProcessID: processID}, Models: models, Production: admission, Feeds: sources, FeedClient: feedClient, DynamicSources: true, AllowedOrigins: origins, AllowedHosts: allowedHosts, Logger: logger}
	if *accessMode == "invited" {
		service.Auth, err = auth.New(db, *publicOrigin)
		if err != nil {
			logger.Error("account sessions", "error", err)
			os.Exit(1)
		}
		if mailSender != nil {
			service.Auth.Delivery = mailSender
		}
		defer service.Auth.Close()
	} else {
		logger.Warn("trusted local prototype access; listener/admin headers are not authentication")
	}
	if *webDir != "" {
		if info, err := os.Stat(filepath.Join(*webDir, "index.html")); err == nil && !info.IsDir() {
			service.WebDir = *webDir
		}
	}
	workflowConfig.WorkerStopTimeout = *drainTimeout
	workflowRuntime := workflows.New(workflowConfig, func(w worker.Worker) { service.RegisterWorkflows(w) }, logger)
	service.Workflows = workflowRuntime
	backgroundCtx, stopBackground := context.WithCancel(context.Background())
	backgroundDone := make(chan struct{})
	leader := &background.Leader{Repository: db, Owner: processID, Logger: logger}
	go func() {
		defer close(backgroundDone)
		leader.Run(backgroundCtx, audioCtx, func(work, activities context.Context) error {
			return runBackground(work, activities, service, workflowRuntime, *refreshInterval, func(work context.Context) error {
				if err := service.RestoreLeaderModels(work, time.Now().UTC()); err != nil {
					return err
				}
				if len(seedArticles) > 0 {
					if _, err := db.Import(work, seedArticles, time.Now().UTC()); err != nil {
						return err
					}
					seedArticles = nil
				}
				return nil
			})
		})
	}()
	handler := service.Handler()
	newServer := func() *http.Server {
		return &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 11 * time.Minute, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 1 << 20}
	}
	server := newServer()
	server.Addr = *addr
	servers := []*http.Server{server}
	serveErrors := make(chan error, 2)
	if operatorListener != nil {
		operatorServer := newServer()
		operatorServer.ConnContext = auth.OperatorConnContext
		servers = append(servers, operatorServer)
		go func() { serveErrors <- operatorServer.Serve(operatorListener) }()
		logger.Info("SSH operator socket listening", "path", *operatorSocket, "group", *operatorGroup)
	}
	service.MarkReady()
	logger.Info("Rill backend listening", "url", "http://"+*addr, "text", text.Info().Name, "speech", speech.Info().Name)
	go func() { serveErrors <- server.ListenAndServe() }()
	failed := false
	select {
	case <-ctx.Done():
	case err = <-serveErrors:
		if err != nil && err != http.ErrServerClosed {
			logger.Error("server failed", "error", err)
			failed = true
		}
	}
	// Main owns the entire drain. ListenAndServe returning ErrServerClosed
	// only means that listeners closed; it does not mean handlers finished.
	if err := drain(service, servers, stopBackground, backgroundDone, abortAudio, *drainTimeout); err != nil {
		logger.Error("shutdown drain reached its bound", "error", err)
	}
	if failed {
		return 1
	}
	return 0
}

func configureStoryJudge(producer *editorial.Producer) {
	producer.JudgeTextProvider = producer.JudgeProvider
	producer.JudgePromptIdentity = func(ctx context.Context) string { return producer.RoleSettingsFingerprint(ctx, domain.RoleJudge) }
}

func splitCSV(value string) []string {
	parts := strings.Split(value, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func localAllowedHosts(listenHost, extraHosts string, publicOrigins ...string) []string {
	hosts := []string{}
	if ip := net.ParseIP(listenHost); ip != nil && ip.IsPrivate() {
		hosts = append(hosts, listenHost)
	}
	hosts = append(hosts, splitCSV(extraHosts)...)
	for _, origin := range publicOrigins {
		u, err := url.Parse(strings.TrimSpace(origin))
		if err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" {
			hosts = append(hosts, u.Hostname())
		}
	}
	return hosts
}
