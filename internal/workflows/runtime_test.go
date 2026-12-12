package workflows

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	taskqueuepb "go.temporal.io/api/taskqueue/v1"
	workflowpb "go.temporal.io/api/workflow/v1"
	workflowservice "go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/worker"
	"google.golang.org/grpc"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type fixtureClient struct {
	client.Client
	execute           func(context.Context, client.StartWorkflowOptions, any, ...any) (client.WorkflowRun, error)
	health            func(context.Context, *client.CheckHealthRequest) (*client.CheckHealthResponse, error)
	describeExecution func(context.Context, string, string) (*workflowservice.DescribeWorkflowExecutionResponse, error)
	describeQueue     func(context.Context, string, enumspb.TaskQueueType) (*workflowservice.DescribeTaskQueueResponse, error)
	close             func()
}

func (c *fixtureClient) DescribeTaskQueue(ctx context.Context, queue string, kind enumspb.TaskQueueType) (*workflowservice.DescribeTaskQueueResponse, error) {
	if c.describeQueue != nil {
		return c.describeQueue(ctx, queue, kind)
	}
	return &workflowservice.DescribeTaskQueueResponse{}, nil
}

func (c *fixtureClient) ExecuteWorkflow(ctx context.Context, options client.StartWorkflowOptions, name any, args ...any) (client.WorkflowRun, error) {
	return c.execute(ctx, options, name, args...)
}

func (c *fixtureClient) CheckHealth(ctx context.Context, request *client.CheckHealthRequest) (*client.CheckHealthResponse, error) {
	if c.health != nil {
		return c.health(ctx, request)
	}
	return &client.CheckHealthResponse{}, nil
}

func (c *fixtureClient) DescribeWorkflowExecution(ctx context.Context, id, runID string) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
	return c.describeExecution(ctx, id, runID)
}

func (c *fixtureClient) Close() {
	if c.close != nil {
		c.close()
	}
}

type fixtureWorker struct {
	worker.Worker
	start func() error
	stop  func()
}

func (w *fixtureWorker) Start() error {
	if w.start != nil {
		return w.start()
	}
	return nil
}

func (w *fixtureWorker) Stop() {
	if w.stop != nil {
		w.stop()
	}
}

func fixtureConfig() Config {
	return Config{Enabled: true, Address: "127.0.0.1:7233", Namespace: "rill-fixture"}
}

func runFixture(t *testing.T, runtime *Runtime) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- runtime.Run(ctx, ctx) }()
	var stopOnce sync.Once
	stop := func() {
		stopOnce.Do(func() {
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("Run: %v", err)
				}
			case <-time.After(2 * time.Second):
				t.Error("runtime did not finish after cancellation")
			}
		})
	}
	t.Cleanup(stop)
	return stop
}

func awaitFixture(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for runtime state")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestDisabledRuntimeDoesNotConnect(t *testing.T) {
	runtime := New(Config{}, nil, nil)
	runtime.dial = func(context.Context, client.Options) (client.Client, error) {
		t.Fatal("disabled runtime attempted network I/O")
		return nil, nil
	}
	if err := runtime.Run(context.Background(), context.Background()); err != nil || runtime.Ready() || runtime.Status() != (Status{}) {
		t.Fatalf("disabled runtime: status=%+v err=%v", runtime.Status(), err)
	}
	if _, err := runtime.Execute(context.Background(), "operation", "fixture", nil); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("disabled execute: %v", err)
	}
}

func TestRuntimeRetriesStartupAndOwnsShutdown(t *testing.T) {
	var logs bytes.Buffer
	var attempts, registrations, stopped, closed atomic.Int32
	runtime := New(fixtureConfig(), func(worker.Worker) { registrations.Add(1) }, slog.New(slog.NewTextHandler(&logs, nil)))
	runtime.reconnectDelay = time.Millisecond
	runtime.dial = func(context.Context, client.Options) (client.Client, error) {
		if attempts.Add(1) < 3 {
			return nil, errors.New("private-fixture-key endpoint payload rejected")
		}
		return &fixtureClient{close: func() { closed.Add(1) }}, nil
	}
	runtime.newWorker = func(_ client.Client, queue string, opts worker.Options) worker.Worker {
		if queue != DefaultTaskQueue || opts.WorkerStopTimeout != DefaultWorkerStopTimeout || opts.MaxConcurrentActivityExecutionSize != maxConcurrentActivities || opts.MaxConcurrentWorkflowTaskPollers > 2 {
			t.Errorf("unexpected task queue or unbounded worker configuration")
		}
		return &fixtureWorker{stop: func() {
			if runtime.Ready() {
				t.Error("runtime remained ready during worker shutdown")
			}
			stopped.Add(1)
		}}
	}
	stop := runFixture(t, runtime)
	awaitFixture(t, runtime.Ready)
	status := runtime.Status()
	if !status.Enabled || !status.Connected || status.ConnectedSince == nil || status.DisconnectedSince != nil || attempts.Load() != 3 || registrations.Load() != 1 {
		t.Fatalf("retry/readiness failed: status=%+v attempts=%d registrations=%d", runtime.Status(), attempts.Load(), registrations.Load())
	}
	stop()
	if runtime.Ready() || stopped.Load() != 1 || closed.Load() != 1 {
		t.Fatalf("incomplete shutdown: ready=%v stopped=%d closed=%d", runtime.Ready(), stopped.Load(), closed.Load())
	}
	if text := logs.String(); !strings.Contains(text, "reconnecting") || strings.Contains(text, "private") || strings.Contains(text, "payload") {
		t.Fatalf("unsafe or absent lifecycle logging: %q", text)
	}
}

func TestRuntimeUnavailableWhileDialingAndCancellationIsPrompt(t *testing.T) {
	started := make(chan struct{})
	runtime := New(fixtureConfig(), nil, nil)
	runtime.dial = func(ctx context.Context, _ client.Options) (client.Client, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	stop := runFixture(t, runtime)
	<-started
	status := runtime.Status()
	if runtime.Ready() || !status.Enabled || status.Connected || status.Polling || status.ConnectedSince != nil || status.DisconnectedSince == nil {
		t.Fatalf("pending connection published readiness: %+v", runtime.Status())
	}
	startedAt := time.Now()
	if _, err := runtime.Execute(context.Background(), "one", "fixture", nil); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("execute during outage: %v", err)
	}
	stop()
	if time.Since(startedAt) > time.Second {
		t.Fatal("unavailable runtime delayed execute or shutdown")
	}
}

// Route child cancellation through AfterFunc so propagation can be held while
// the canceled parent wakes the runtime's stop path.
type gatedActivityCancellation struct {
	context.Context
	propagate <-chan struct{}
}

func (gatedActivityCancellation) Value(any) any { return nil }

func (c gatedActivityCancellation) AfterFunc(f func()) func() bool {
	return context.AfterFunc(c.Context, func() {
		<-c.propagate
		f()
	})
}

func TestRuntimeCancelsActivitiesBeforeWorkerStopOnLeadershipLoss(t *testing.T) {
	for _, sharedRoot := range []bool{true, false} {
		name := "leader_abort_callback"
		if sharedRoot {
			name = "shared_stop_and_abort"
		}
		t.Run(name, func(t *testing.T) {
			ctx, stop := context.WithCancel(context.Background())
			defer stop()
			abortCtx, abort := context.WithCancel(context.Background())
			defer abort()
			if sharedRoot {
				ctx = abortCtx
			} else {
				// Leader.Run also forwards activity cancellation to graceful stop
				// with AfterFunc; that callback can beat activity-child propagation.
				stopAbort := context.AfterFunc(abortCtx, stop)
				defer stopAbort()
			}
			propagate := make(chan struct{})
			defer close(propagate)
			ready := make(chan struct{})
			var readyOnce sync.Once
			runtime := New(fixtureConfig(), nil, nil)
			runtime.dial = func(context.Context, client.Options) (client.Client, error) {
				return &fixtureClient{describeQueue: func(context.Context, string, enumspb.TaskQueueType) (*workflowservice.DescribeTaskQueueResponse, error) {
					readyOnce.Do(func() { close(ready) })
					return &workflowservice.DescribeTaskQueueResponse{}, nil
				}}, nil
			}
			var checked atomic.Bool
			var activityRoot context.Context
			runtime.newWorker = func(_ client.Client, _ string, options worker.Options) worker.Worker {
				activityRoot = options.BackgroundActivityContext
				return &fixtureWorker{stop: func() {
					if activityRoot == nil || activityRoot.Err() == nil {
						t.Error("provider Activity root remained live after leadership loss")
					}
					checked.Store(true)
				}}
			}
			done := make(chan error, 1)
			go func() { done <- runtime.Run(ctx, gatedActivityCancellation{abortCtx, propagate}) }()
			select {
			case <-ready:
			case <-time.After(2 * time.Second):
				t.Fatal("runtime did not become ready")
			}
			abort()
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("Run: %v", err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("runtime did not finish after leadership loss")
			}
			if !checked.Load() {
				t.Fatal("worker stop did not join activity cleanup")
			}
			if activityRoot == nil || !errors.Is(activityRoot.Err(), context.Canceled) {
				t.Fatal("activity root remained live after worker cleanup")
			}
		})
	}
}

func TestRuntimeConfiguresSecureDialAndDiscardsSDKPayloadLogs(t *testing.T) {
	var logs bytes.Buffer
	cfg := Config{Enabled: true, Address: "temporal.example.test:7233", Namespace: "rill", TLS: true, APIKey: "private-fixture-key"}
	runtime := New(cfg, nil, slog.New(slog.NewTextHandler(&logs, nil)))
	runtime.dial = func(_ context.Context, options client.Options) (client.Client, error) {
		security := options.ConnectionOptions
		if security.TLS == nil || security.TLS.MinVersion < tls.VersionTLS12 || security.TLS.ServerName != "temporal.example.test" || security.TLSDisabled || options.Credentials == nil {
			t.Error("configured credentials were not protected by authenticated TLS")
		}
		options.Logger.Error("private-fixture-key", "arguments", "private provider payload")
		return &fixtureClient{}, nil
	}
	runtime.newWorker = func(client.Client, string, worker.Options) worker.Worker { return &fixtureWorker{} }
	stop := runFixture(t, runtime)
	awaitFixture(t, runtime.Ready)
	stop()
	if strings.Contains(logs.String(), "private") || strings.Contains(logs.String(), cfg.Address) {
		t.Fatal("SDK logs disclosed configuration or private payloads")
	}
}

func TestRuntimeHealthOutageKeepsRunningWorkAndRestoresReadiness(t *testing.T) {
	var attempts, stopped, closed atomic.Int32
	var failHealth atomic.Bool
	runtime := New(fixtureConfig(), nil, nil)
	runtime.healthInterval = time.Millisecond
	runtime.reconnectDelay = time.Millisecond
	runtime.dial = func(context.Context, client.Options) (client.Client, error) {
		attempts.Add(1)
		return &fixtureClient{
			close: func() { closed.Add(1) },
			health: func(context.Context, *client.CheckHealthRequest) (*client.CheckHealthResponse, error) {
				if failHealth.Load() {
					return nil, errors.New("private-payload")
				}
				return &client.CheckHealthResponse{}, nil
			},
		}, nil
	}
	runtime.newWorker = func(client.Client, string, worker.Options) worker.Worker {
		return &fixtureWorker{stop: func() { stopped.Add(1) }}
	}
	stop := runFixture(t, runtime)
	awaitFixture(t, runtime.Ready)
	failHealth.Store(true)
	awaitFixture(t, func() bool { return !runtime.Ready() })
	if _, err := runtime.Execute(context.Background(), "operation", "fixture", nil); err != ErrUnavailable {
		t.Fatalf("outage still admitted new workflows: %v", err)
	}
	if stopped.Load() != 0 || closed.Load() != 0 {
		t.Fatal("transient outage canceled an existing worker")
	}
	failHealth.Store(false)
	awaitFixture(t, runtime.Ready)
	if attempts.Load() != 1 {
		t.Fatal("health recovery recreated the worker/client")
	}
	stop()
	if stopped.Load() != 1 || closed.Load() != 1 {
		t.Fatal("recovered connection was not shut down")
	}
}

func TestRuntimeConnectionStateClocksSurviveRepeatedFailures(t *testing.T) {
	var failHealth atomic.Bool
	var checks atomic.Int32
	runtime := New(fixtureConfig(), nil, nil)
	runtime.healthInterval = time.Millisecond
	runtime.dial = func(context.Context, client.Options) (client.Client, error) {
		return &fixtureClient{health: func(context.Context, *client.CheckHealthRequest) (*client.CheckHealthResponse, error) {
			checks.Add(1)
			if failHealth.Load() {
				return nil, errors.New("fixture outage")
			}
			return &client.CheckHealthResponse{}, nil
		}}, nil
	}
	runtime.newWorker = func(client.Client, string, worker.Options) worker.Worker { return &fixtureWorker{} }
	initial := runtime.Status()
	if initial.DisconnectedSince == nil || initial.ConnectedSince != nil {
		t.Fatal("startup outage has no clock", initial)
	}
	stop := runFixture(t, runtime)
	awaitFixture(t, runtime.Ready)
	first := runtime.Status()
	if first.ConnectedSince == nil || first.ConnectedSince.Before(*initial.DisconnectedSince) {
		t.Fatal("connection has no transition time", first)
	}
	count := checks.Load()
	awaitFixture(t, func() bool { return checks.Load() >= count+3 })
	if !runtime.Status().ConnectedSince.Equal(*first.ConnectedSince) {
		t.Fatal("successful probes reset the connection clock")
	}
	failHealth.Store(true)
	awaitFixture(t, func() bool { return !runtime.Ready() })
	outage := runtime.Status()
	if outage.DisconnectedSince == nil || outage.ConnectedSince != nil || outage.Polling || !outage.DisconnectedSince.After(*first.ConnectedSince) {
		t.Fatal("outage did not replace the connection clock", outage)
	}
	count = checks.Load()
	awaitFixture(t, func() bool { return checks.Load() >= count+3 })
	if !runtime.Status().DisconnectedSince.Equal(*outage.DisconnectedSince) {
		t.Fatal("repeated failures reset the outage clock")
	}
	failHealth.Store(false)
	awaitFixture(t, runtime.Ready)
	recovered := runtime.Status()
	if recovered.ConnectedSince == nil || recovered.DisconnectedSince != nil || !recovered.ConnectedSince.After(*outage.DisconnectedSince) {
		t.Fatal("reconnect did not start a fresh connection clock", recovered)
	}
	// A caller receives a snapshot, not a mutable pointer into runtime state.
	*recovered.ConnectedSince = time.Time{}
	if runtime.Status().ConnectedSince.IsZero() {
		t.Fatal("status caller mutated runtime state")
	}
	stop()
	if stopped := runtime.Status(); stopped.Polling || stopped.Connected || stopped.DisconnectedSince == nil {
		t.Fatal("shutdown retained readiness", stopped)
	}
}

func TestRuntimeObservesOwnRecentWorkflowAndActivityPollers(t *testing.T) {
	var mode, calls atomic.Int32
	runtime := New(fixtureConfig(), nil, nil)
	runtime.healthInterval = time.Millisecond
	runtime.dial = func(_ context.Context, options client.Options) (client.Client, error) {
		if options.Identity != runtime.identity || options.Identity == "rill-workflows" || New(fixtureConfig(), nil, nil).identity == options.Identity {
			t.Error("worker identity is not unique to this runtime")
		}
		return &fixtureClient{describeQueue: func(ctx context.Context, queue string, kind enumspb.TaskQueueType) (*workflowservice.DescribeTaskQueueResponse, error) {
			calls.Add(1)
			if _, bounded := ctx.Deadline(); !bounded || queue != DefaultTaskQueue {
				t.Error("poller observation has no bounded deadline or uses the wrong queue")
			}
			poller := &taskqueuepb.PollerInfo{Identity: runtime.identity, LastAccessTime: timestamppb.Now()}
			switch mode.Load() {
			case 0:
				poller.Identity = "another-rill-process"
			case 1:
				if kind == enumspb.TASK_QUEUE_TYPE_ACTIVITY {
					return &workflowservice.DescribeTaskQueueResponse{}, nil
				}
			case 3:
				if kind == enumspb.TASK_QUEUE_TYPE_WORKFLOW {
					poller.LastAccessTime = timestamppb.New(time.Now().Add(-3 * time.Minute))
				}
			case 4:
				return nil, errors.New("fixture observation failure")
			case 5:
				poller.LastAccessTime = nil
			}
			return &workflowservice.DescribeTaskQueueResponse{Pollers: []*taskqueuepb.PollerInfo{poller}}, nil
		}}, nil
	}
	runtime.newWorker = func(client.Client, string, worker.Options) worker.Worker { return &fixtureWorker{} }
	stop := runFixture(t, runtime)
	awaitFixture(t, runtime.Ready)
	for _, fixture := range []struct {
		mode int32
		want bool
	}{{0, false}, {1, false}, {2, true}, {3, false}, {2, true}, {4, false}, {2, true}, {5, false}} {
		mode.Store(fixture.mode)
		before := calls.Load()
		awaitFixture(t, func() bool { return calls.Load() >= before+4 && runtime.Status().Polling == fixture.want })
		if !runtime.Ready() {
			t.Fatal("poller absence discarded a healthy connection")
		}
	}
	stop()
	if runtime.Status().Polling {
		t.Fatal("stopped workers still reported polling")
	}
}

type fixtureBusyActivity struct {
	interceptor.ActivityInboundInterceptorBase
	outbound interceptor.ActivityOutboundInterceptor
	started  chan<- interceptor.ActivityOutboundInterceptor
	release  <-chan struct{}
}

func (a *fixtureBusyActivity) Init(outbound interceptor.ActivityOutboundInterceptor) error {
	a.outbound = outbound
	return nil
}

func (a *fixtureBusyActivity) ExecuteActivity(ctx context.Context, _ *interceptor.ExecuteActivityInput) (any, error) {
	a.outbound.RecordHeartbeat(ctx)
	a.started <- a.outbound
	select {
	case <-ctx.Done():
	case <-a.release:
	}
	return nil, nil
}

type fixtureActivityOutbound struct {
	interceptor.ActivityOutboundInterceptorBase
}

func (*fixtureActivityOutbound) RecordHeartbeat(context.Context, ...any) {}

func TestRuntimeBusyProgressingActivitiesRemainHealthyAfterPollsExpire(t *testing.T) {
	var missingWorkflow atomic.Bool
	var observations atomic.Int32
	var activityJobs sync.WaitGroup
	runtime := New(fixtureConfig(), nil, nil)
	runtime.healthInterval = time.Millisecond
	started := make(chan interceptor.ActivityOutboundInterceptor, 4)
	release := make(chan struct{})
	runtime.dial = func(context.Context, client.Options) (client.Client, error) {
		return &fixtureClient{describeQueue: func(_ context.Context, _ string, kind enumspb.TaskQueueType) (*workflowservice.DescribeTaskQueueResponse, error) {
			observations.Add(1)
			lastPoll := time.Now()
			if kind == enumspb.TASK_QUEUE_TYPE_ACTIVITY || missingWorkflow.Load() {
				// All activity slots have been executing since before poll expiry.
				lastPoll = lastPoll.Add(-3 * time.Minute)
			}
			return &workflowservice.DescribeTaskQueueResponse{Pollers: []*taskqueuepb.PollerInfo{{
				Identity: runtime.identity, LastAccessTime: timestamppb.New(lastPoll),
			}}}, nil
		}}, nil
	}
	runtime.newWorker = func(_ client.Client, _ string, options worker.Options) worker.Worker {
		return &fixtureWorker{start: func() error {
			for range 4 {
				var call interceptor.ActivityInboundInterceptor = &fixtureBusyActivity{started: started, release: release}
				for i := len(options.Interceptors) - 1; i >= 0; i-- {
					call = options.Interceptors[i].InterceptActivity(options.BackgroundActivityContext, call)
				}
				if err := call.Init(&fixtureActivityOutbound{}); err != nil {
					return err
				}
				activityJobs.Go(func() {
					_, _ = call.ExecuteActivity(options.BackgroundActivityContext, &interceptor.ExecuteActivityInput{})
				})
			}
			return nil
		}, stop: activityJobs.Wait}
	}
	stop := runFixture(t, runtime)
	for range 4 {
		select {
		case outbound := <-started:
			outbound.RecordHeartbeat(context.Background())
		case <-time.After(time.Second):
			t.Fatal("busy activity did not start")
		}
	}
	// Wait for the observation to be published, not merely for its RPC to start.
	awaitFixture(t, func() bool { return observations.Load() >= 4 && runtime.Status().Polling })
	payload, err := json.Marshal(runtime.Status())
	var status map[string]any
	if err != nil || json.Unmarshal(payload, &status) != nil || status["activity_saturated"] != true {
		t.Fatal("healthy saturation was not reported separately", string(payload), err)
	}
	// Activity saturation must never hide a missing workflow poller.
	missingWorkflow.Store(true)
	awaitFixture(t, func() bool { return !runtime.Status().Polling })
	missingWorkflow.Store(false)
	awaitFixture(t, func() bool { return runtime.Status().Polling })
	close(release)
	activityJobs.Wait()
	awaitFixture(t, func() bool { return !runtime.Status().Polling })
	stop()
	payload, _ = json.Marshal(runtime.Status())
	if json.Unmarshal(payload, &status) != nil || status["activity_saturated"] != false {
		t.Fatal("shutdown retained activity saturation", string(payload))
	}
}

func TestRuntimePollerObservationStopsWithLifecycle(t *testing.T) {
	describing := make(chan struct{})
	var once sync.Once
	runtime := New(fixtureConfig(), nil, nil)
	runtime.dial = func(context.Context, client.Options) (client.Client, error) {
		return &fixtureClient{describeQueue: func(ctx context.Context, _ string, _ enumspb.TaskQueueType) (*workflowservice.DescribeTaskQueueResponse, error) {
			once.Do(func() { close(describing) })
			<-ctx.Done()
			return nil, ctx.Err()
		}}, nil
	}
	runtime.newWorker = func(client.Client, string, worker.Options) worker.Worker { return &fixtureWorker{} }
	stop := runFixture(t, runtime)
	select {
	case <-describing:
	case <-time.After(time.Second):
		t.Fatal("runtime did not inspect its workers")
	}
	stop()
}

func TestRuntimeFatalWorkerFailureReconnects(t *testing.T) {
	var attempts, stopped, closed atomic.Int32
	workerOptions := make(chan worker.Options, 2)
	runtime := New(fixtureConfig(), nil, nil)
	runtime.reconnectDelay = time.Millisecond
	runtime.dial = func(context.Context, client.Options) (client.Client, error) {
		attempts.Add(1)
		return &fixtureClient{close: func() { closed.Add(1) }}, nil
	}
	runtime.newWorker = func(_ client.Client, _ string, options worker.Options) worker.Worker {
		workerOptions <- options
		return &fixtureWorker{stop: func() { stopped.Add(1) }}
	}
	stop := runFixture(t, runtime)
	awaitFixture(t, runtime.Ready)
	options := <-workerOptions
	options.OnFatalError(errors.New("private worker error"))
	awaitFixture(t, func() bool { return attempts.Load() == 2 && runtime.Ready() })
	if stopped.Load() != 1 || closed.Load() != 1 {
		t.Fatal("fatal worker was not cleaned up before reconnecting")
	}
	stop()
}

func TestExecuteJoinsStableWorkflowAndSanitizesFailure(t *testing.T) {
	var calls atomic.Int32
	existing := &struct{ client.WorkflowRun }{}
	runtime := New(fixtureConfig(), nil, nil)
	runtime.dial = func(context.Context, client.Options) (client.Client, error) {
		return &fixtureClient{execute: func(ctx context.Context, options client.StartWorkflowOptions, name any, args ...any) (client.WorkflowRun, error) {
			if options.ID != "stable-operation" || options.TaskQueue != DefaultTaskQueue || options.WorkflowIDConflictPolicy != enumspb.WORKFLOW_ID_CONFLICT_POLICY_USE_EXISTING || options.WorkflowIDReusePolicy != enumspb.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE || options.WorkflowExecutionErrorWhenAlreadyStarted {
				t.Error("workflow operation can restart or duplicate its prior receipt")
			}
			if name != "fixture" || len(args) != 1 || args[0] != "private-reference-id" {
				t.Error("unexpected workflow invocation")
			}
			if _, bounded := ctx.Deadline(); !bounded {
				t.Error("workflow admission lacks a bounded deadline")
			}
			if calls.Add(1) == 3 {
				return nil, errors.New("private provider payload")
			}
			return existing, nil
		}}, nil
	}
	runtime.newWorker = func(client.Client, string, worker.Options) worker.Worker { return &fixtureWorker{} }
	runFixture(t, runtime)
	awaitFixture(t, runtime.Ready)
	for range 2 {
		run, err := runtime.Execute(context.Background(), "stable-operation", "fixture", "private-reference-id")
		if err != nil || run != existing {
			t.Fatalf("existing operation was not joined: %v", err)
		}
	}
	if _, err := runtime.Execute(context.Background(), "stable-operation", "fixture", "private-reference-id"); err != ErrUnavailable {
		t.Fatalf("raw SDK error escaped: %v", err)
	}
}

// A real SDK dial against a silent in-memory connection must respect cancellation;
// otherwise a service outage could hold application shutdown for its RPC limit.
func TestSDKUnavailableDialCancels(t *testing.T) {
	accepted := make(chan net.Conn, 1)
	runtime := New(fixtureConfig(), nil, nil)
	runtime.dial = func(ctx context.Context, options client.Options) (client.Client, error) {
		options.ConnectionOptions.DialOptions = append(options.ConnectionOptions.DialOptions,
			grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
				connection, peer := net.Pipe()
				select {
				case accepted <- peer:
					return connection, nil
				case <-ctx.Done():
					_ = connection.Close()
					_ = peer.Close()
					return nil, ctx.Err()
				}
			}))
		return client.DialContext(ctx, options)
	}
	stop := runFixture(t, runtime)
	select {
	case conn := <-accepted:
		t.Cleanup(func() { _ = conn.Close() })
	case <-time.After(time.Second):
		t.Fatal("SDK never attempted local fixture connection")
	}
	stop()
	if runtime.Ready() {
		t.Fatal("silent fixture became ready")
	}
}

type startupFixtureServer struct {
	workflowservice.UnimplementedWorkflowServiceServer
	describeStarted chan struct{}
	started         sync.Once
}

func (*startupFixtureServer) GetSystemInfo(context.Context, *workflowservice.GetSystemInfoRequest) (*workflowservice.GetSystemInfoResponse, error) {
	return &workflowservice.GetSystemInfoResponse{}, nil
}

func (s *startupFixtureServer) DescribeNamespace(ctx context.Context, _ *workflowservice.DescribeNamespaceRequest) (*workflowservice.DescribeNamespaceResponse, error) {
	s.started.Do(func() { close(s.describeStarted) })
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestSDKWorkerStartupCancellationBindsBackgroundRPCs(t *testing.T) {
	listener := bufconn.Listen(1024 * 1024)
	t.Cleanup(func() { _ = listener.Close() })
	server := grpc.NewServer()
	fixture := &startupFixtureServer{describeStarted: make(chan struct{})}
	workflowservice.RegisterWorkflowServiceServer(server, fixture)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	runtime := New(fixtureConfig(), nil, nil)
	runtime.dial = func(ctx context.Context, options client.Options) (client.Client, error) {
		options.ConnectionOptions.DialOptions = append(options.ConnectionOptions.DialOptions,
			grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }))
		return client.DialContext(ctx, options)
	}
	stopCtx, stop := context.WithCancel(context.Background())
	defer stop()
	abortCtx, abort := context.WithCancel(context.Background())
	defer abort()
	done := make(chan error, 1)
	go func() { done <- runtime.Run(stopCtx, abortCtx) }()
	select {
	case <-fixture.describeStarted:
	case <-time.After(time.Second):
		t.Fatal("worker did not attempt namespace startup")
	}
	stop()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("graceful stop did not cancel startup namespace verification")
	}
	if abortCtx.Err() != nil {
		t.Fatal("startup cancellation reached the hard-abort lifetime")
	}
	if runtime.Ready() {
		t.Fatal("incomplete worker startup published readiness")
	}
}

func TestRuntimeExecutionClosedDistinguishesOutageAndUnsubmittedWork(t *testing.T) {
	for _, tc := range []struct {
		name        string
		status      enumspb.WorkflowExecutionStatus
		err         error
		want        bool
		unavailable bool
	}{
		{name: "running", status: enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING},
		{name: "completed", status: enumspb.WORKFLOW_EXECUTION_STATUS_COMPLETED, want: true},
		{name: "failed", status: enumspb.WORKFLOW_EXECUTION_STATUS_FAILED, want: true},
		{name: "not submitted", err: serviceerror.NewNotFound("fixture missing")},
		{name: "outage", err: serviceerror.NewUnavailable("fixture unavailable"), unavailable: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runtime := New(fixtureConfig(), nil, nil)
			runtime.client = &fixtureClient{describeExecution: func(ctx context.Context, id, runID string) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
				if id != "workflow-generation" || runID != "" {
					t.Fatal("describe changed exact workflow identity", id, runID)
				}
				if _, bounded := ctx.Deadline(); !bounded {
					t.Fatal("describe had no bounded RPC deadline")
				}
				return &workflowservice.DescribeWorkflowExecutionResponse{WorkflowExecutionInfo: &workflowpb.WorkflowExecutionInfo{Status: tc.status}}, tc.err
			}}
			closed, err := runtime.ExecutionClosed(context.Background(), "workflow-generation")
			if closed != tc.want || errors.Is(err, ErrUnavailable) != tc.unavailable {
				t.Fatalf("closed=%v err=%v", closed, err)
			}
		})
	}
}
