package workflows

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"log/slog"
	"net"
	"sync"
	"time"

	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/worker"
	"google.golang.org/grpc"
)

var ErrUnavailable = errors.New("durable workflows are temporarily unavailable")

type Status struct {
	Enabled           bool       `json:"enabled"`
	Connected         bool       `json:"connected"`
	ConnectedSince    *time.Time `json:"connected_since"`
	DisconnectedSince *time.Time `json:"disconnected_since"`
	Polling           bool       `json:"polling"`
	ActivitySaturated bool       `json:"activity_saturated"`
}

// Runtime shares the app's service implementations through explicit registration.
// Its connection lifecycle is independent of HTTP startup and cached reads.
type Runtime struct {
	cfg      Config
	register func(worker.Worker)
	logger   *slog.Logger

	mu                sync.RWMutex
	running           bool
	client            client.Client
	polling           bool
	activitySaturated bool
	since             time.Time
	identity          string

	dial           func(context.Context, client.Options) (client.Client, error)
	newWorker      func(client.Client, string, worker.Options) worker.Worker
	reconnectDelay time.Duration
	healthInterval time.Duration
	rpcTimeout     time.Duration
}

// New only constructs local state. Run performs all network I/O and should be
// launched in the application's background lifecycle, without awaiting readiness.
func New(cfg Config, register func(worker.Worker), logger *slog.Logger) *Runtime {
	r := &Runtime{
		cfg: cfg.withDefaults(), register: register, logger: logger,
		identity: "rill-workflows-" + rand.Text(),
		dial:     client.DialContext, newWorker: worker.New,
		reconnectDelay: 5 * time.Second, healthInterval: 15 * time.Second,
		rpcTimeout: 5 * time.Second,
	}
	if cfg.Enabled {
		r.since = time.Now().UTC()
	}
	return r
}

func (r *Runtime) ProductionDeadline() time.Duration {
	if r == nil {
		return DefaultProductionDeadline
	}
	return r.cfg.ProductionDeadline
}

func (r *Runtime) Ready() bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.client != nil
}

func (r *Runtime) Status() Status {
	if r == nil {
		return Status{}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	status := Status{Enabled: r.cfg.Enabled, Connected: r.client != nil, Polling: r.polling, ActivitySaturated: r.activitySaturated}
	if r.cfg.Enabled {
		since := r.since
		if status.Connected {
			status.ConnectedSince = &since
		} else {
			status.DisconnectedSince = &since
		}
	}
	return status
}

// setConnection preserves the outage clock across retries and health probes.
func (r *Runtime) setConnection(connection client.Client, polling, activitySaturated bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if (r.client == nil) != (connection == nil) {
		r.since = time.Now().UTC()
	}
	r.client = connection
	r.polling = connection != nil && polling
	r.activitySaturated = connection != nil && activitySaturated
}

// Run stops polling on ctx cancellation, retaining in-flight activities and RPCs
// until completion. The abort root cancels them on lease loss or the drain bound.
// An outage never fails app startup.
// Configuration errors remain actionable local errors and contain no values.
func (r *Runtime) Run(ctx, abort context.Context) error {
	if r == nil || !r.cfg.Enabled {
		return nil
	}
	if err := r.cfg.Validate(); err != nil {
		return err
	}
	r.mu.Lock()
	if r.running {
		r.mu.Unlock()
		return errors.New("durable workflow runtime is already running")
	}
	r.running = true
	r.mu.Unlock()
	defer func() {
		r.setConnection(nil, false, false)
		r.mu.Lock()
		r.running = false
		r.mu.Unlock()
	}()

	outageLogged := false
	onUnavailable := func() {
		if !outageLogged && r.logger != nil {
			r.logger.Warn("durable workflow runtime unavailable; reconnecting")
		}
		outageLogged = true
	}
	for ctx.Err() == nil {
		r.runConnection(ctx, abort, func() {
			outageLogged = false
			if r.logger != nil {
				r.logger.Info("durable workflow runtime connected")
			}
		}, onUnavailable)
		if ctx.Err() != nil {
			break
		}
		onUnavailable()
		timer := time.NewTimer(r.reconnectDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
	return nil
}

func (r *Runtime) runConnection(ctx, abort context.Context, onReady, onUnavailable func()) {
	workerCtx, cancelWorker := context.WithCancel(abort)
	defer cancelWorker()
	dialCtx, cancel := context.WithTimeout(ctx, r.rpcTimeout)
	connection, err := r.dial(dialCtx, r.clientOptions(workerCtx, ctx))
	cancel()
	if err != nil {
		return
	}
	defer connection.Close()
	fatal := make(chan struct{}, 1)
	activities := &activityMonitor{}
	w := r.newWorker(connection, r.cfg.TaskQueue, worker.Options{
		BackgroundActivityContext:              workerCtx,
		MaxConcurrentActivityExecutionSize:     maxConcurrentActivities,
		MaxConcurrentWorkflowTaskExecutionSize: 8,
		MaxConcurrentActivityTaskPollers:       2,
		MaxConcurrentWorkflowTaskPollers:       2,
		WorkerStopTimeout:                      r.cfg.WorkerStopTimeout,
		Interceptors:                           []interceptor.WorkerInterceptor{activities},
		OnFatalError: func(error) {
			select {
			case fatal <- struct{}{}:
			default:
			}
		},
	})
	if r.register != nil {
		r.register(w)
	}
	// Parent cancellation can wake ctx before reaching workerCtx. Fence hard
	// aborts before Stop joins activities; ordinary ctx cancellation must still
	// retain their root and RPC transport throughout the graceful drain.
	defer func() {
		if abort.Err() != nil {
			cancelWorker()
		}
		w.Stop()
	}()
	if err := w.Start(); err != nil {
		return
	}
	if ctx.Err() != nil {
		return
	}
	r.setConnection(connection, false, false)
	connected := true
	defer r.setConnection(nil, false, false)
	onReady()
	observeWorkers := func() {
		saturated, progressing := activities.status(time.Now())
		r.setConnection(connection, r.workersPolling(ctx, connection, progressing), saturated)
	}
	observeWorkers()

	ticker := time.NewTicker(r.healthInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-fatal:
			return
		case <-ticker.C:
			healthCtx, cancel := context.WithTimeout(ctx, r.rpcTimeout)
			_, err := connection.CheckHealth(healthCtx, &client.CheckHealthRequest{})
			cancel()
			if err != nil {
				// Preserve in-flight activities while the SDK transport reconnects.
				// Restarting workers during an outage could cancel a paid attempt.
				if connected {
					r.setConnection(nil, false, false)
					connected = false
					onUnavailable()
				}
			} else {
				observeWorkers()
				if !connected {
					connected = true
					onReady()
				}
			}
		}
	}
}

// DescribeTaskQueue reports recent polls. Require this runtime's unique worker
// identity on both queues, rather than another process or worker Start success.
// The long-poll timeout can exceed a minute, so evidence expires after two.
// Busy, heartbeating activity execution substitutes for activity polls only;
// workflow polls are still required. Saturation is reported separately.
// All I/O stays in the bounded background lifecycle, never an HTTP status read.
func (r *Runtime) workersPolling(ctx context.Context, connection client.Client, activitiesProgressing bool) bool {
	ctx, cancel := context.WithTimeout(ctx, r.rpcTimeout)
	defer cancel()
	for _, kind := range []enumspb.TaskQueueType{enumspb.TASK_QUEUE_TYPE_WORKFLOW, enumspb.TASK_QUEUE_TYPE_ACTIVITY} {
		if kind == enumspb.TASK_QUEUE_TYPE_ACTIVITY && activitiesProgressing {
			continue
		}
		queue, err := connection.DescribeTaskQueue(ctx, r.cfg.TaskQueue, kind)
		if err != nil {
			return false
		}
		found := false
		for _, poller := range queue.GetPollers() {
			last := poller.GetLastAccessTime()
			if poller.GetIdentity() == r.identity && last != nil && last.CheckValid() == nil && time.Since(last.AsTime()) <= 2*time.Minute {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// Execute starts or joins one stable operation. While history is retained,
// REJECT_DUPLICATE returns the prior WorkflowRun for a closed workflow as well.
// Callers must enforce operation identity beyond Temporal history retention.
func (r *Runtime) Execute(ctx context.Context, workflowID, workflowName string, input any) (client.WorkflowRun, error) {
	if r == nil || workflowID == "" || workflowName == "" {
		return nil, ErrUnavailable
	}
	r.mu.RLock()
	connection := r.client
	r.mu.RUnlock()
	if connection == nil {
		return nil, ErrUnavailable
	}
	rpcCtx, cancel := context.WithTimeout(ctx, r.rpcTimeout)
	defer cancel()
	run, err := connection.ExecuteWorkflow(rpcCtx, client.StartWorkflowOptions{
		ID: workflowID, TaskQueue: r.cfg.TaskQueue,
		WorkflowIDConflictPolicy:                 enumspb.WORKFLOW_ID_CONFLICT_POLICY_USE_EXISTING,
		WorkflowIDReusePolicy:                    enumspb.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE,
		WorkflowExecutionErrorWhenAlreadyStarted: false,
	}, workflowName, input)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrUnavailable
	}
	return run, nil
}

// ExecutionClosed reconciles abandoned SQLite receipts without creating another
// execution or treating a temporary Temporal outage as a domain outcome.
func (r *Runtime) ExecutionClosed(ctx context.Context, workflowID string) (bool, error) {
	if r == nil || workflowID == "" {
		return false, ErrUnavailable
	}
	r.mu.RLock()
	connection := r.client
	r.mu.RUnlock()
	if connection == nil {
		return false, ErrUnavailable
	}
	rpcCtx, cancel := context.WithTimeout(ctx, r.rpcTimeout)
	defer cancel()
	description, err := connection.DescribeWorkflowExecution(rpcCtx, workflowID, "")
	if err != nil {
		var missing *serviceerror.NotFound
		if errors.As(err, &missing) {
			return false, nil
		}
		return false, ErrUnavailable
	}
	if description == nil || description.WorkflowExecutionInfo == nil {
		return false, ErrUnavailable
	}
	status := description.WorkflowExecutionInfo.Status
	return status != enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING && status != enumspb.WORKFLOW_EXECUTION_STATUS_UNSPECIFIED, nil
}

func (r *Runtime) clientOptions(ctx, startup context.Context) client.Options {
	options := client.Options{
		HostPort: r.cfg.Address, Namespace: r.cfg.Namespace,
		Identity: r.identity, Logger: quietSDKLogger{},
		ConnectionOptions: client.ConnectionOptions{
			GetSystemInfoTimeout: r.rpcTimeout,
			// Some SDK worker RPCs use background contexts. Activity heartbeats
			// and completions retain the hard-abort lifetime during graceful stop.
			// Namespace verification can stop immediately without canceling any
			// activity that the SDK may already have started.
			DialOptions: []grpc.DialOption{grpc.WithUnaryInterceptor(func(callCtx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoke grpc.UnaryInvoker, opts ...grpc.CallOption) error {
				boundCtx, cancel := context.WithCancel(callCtx)
				stop := context.AfterFunc(ctx, cancel)
				defer stop()
				if method == "/temporal.api.workflowservice.v1.WorkflowService/DescribeNamespace" {
					stopStartup := context.AfterFunc(startup, cancel)
					defer stopStartup()
				}
				defer cancel()
				return invoke(boundCtx, method, req, reply, cc, opts...)
			})},
		},
	}
	if r.cfg.TLS {
		host, _, _ := net.SplitHostPort(r.cfg.Address)
		options.ConnectionOptions.TLS = &tls.Config{MinVersion: tls.VersionTLS12, ServerName: host}
	} else {
		options.ConnectionOptions.TLSDisabled = true
	}
	if r.cfg.APIKey != "" {
		options.Credentials = client.NewAPIKeyStaticCredentials(r.cfg.APIKey)
	}
	return options
}

// SDK messages can contain activity errors, workflow arguments and endpoints.
// Application lifecycle events above provide deliberately bounded diagnostics.
type quietSDKLogger struct{}

func (quietSDKLogger) Debug(string, ...any) {}
func (quietSDKLogger) Info(string, ...any)  {}
func (quietSDKLogger) Warn(string, ...any)  {}
func (quietSDKLogger) Error(string, ...any) {}
