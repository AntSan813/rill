package workflows

import (
	"context"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	commonpb "go.temporal.io/api/common/v1"
	enumspb "go.temporal.io/api/enums/v1"
	namespacepb "go.temporal.io/api/namespace/v1"
	workflowservice "go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/worker"
	"google.golang.org/grpc"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// This fixture exercises the real SDK worker, heartbeat and completion RPCs;
// the only activity is a blocked local function, with no provider transport.
type drainingSDKServer struct {
	workflowservice.UnimplementedWorkflowServiceServer
	taken             atomic.Bool
	heartbeatInDrain  atomic.Bool
	shutdown          chan struct{}
	shutdownOnce      sync.Once
	completion        chan struct{}
	acknowledge       chan struct{}
	completionAborted atomic.Bool
}

func (*drainingSDKServer) GetSystemInfo(context.Context, *workflowservice.GetSystemInfoRequest) (*workflowservice.GetSystemInfoResponse, error) {
	return &workflowservice.GetSystemInfoResponse{}, nil
}

func (*drainingSDKServer) DescribeNamespace(context.Context, *workflowservice.DescribeNamespaceRequest) (*workflowservice.DescribeNamespaceResponse, error) {
	return &workflowservice.DescribeNamespaceResponse{NamespaceInfo: &namespacepb.NamespaceInfo{Name: "rill-fixture", State: enumspb.NAMESPACE_STATE_REGISTERED}}, nil
}

func (s *drainingSDKServer) ShutdownWorker(context.Context, *workflowservice.ShutdownWorkerRequest) (*workflowservice.ShutdownWorkerResponse, error) {
	s.shutdownOnce.Do(func() { close(s.shutdown) })
	return &workflowservice.ShutdownWorkerResponse{}, nil
}

func (s *drainingSDKServer) PollWorkflowTaskQueue(ctx context.Context, _ *workflowservice.PollWorkflowTaskQueueRequest) (*workflowservice.PollWorkflowTaskQueueResponse, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.shutdown:
		return &workflowservice.PollWorkflowTaskQueueResponse{}, nil
	}
}

func (s *drainingSDKServer) PollActivityTaskQueue(ctx context.Context, _ *workflowservice.PollActivityTaskQueueRequest) (*workflowservice.PollActivityTaskQueueResponse, error) {
	if s.taken.CompareAndSwap(false, true) {
		return &workflowservice.PollActivityTaskQueueResponse{
			TaskToken: []byte("exact-draining-activity"), ActivityId: "draining",
			ActivityType:      &commonpb.ActivityType{Name: "drain-fixture"},
			WorkflowExecution: &commonpb.WorkflowExecution{WorkflowId: "drain-fixture", RunId: "drain-run"},
			ScheduledTime:     timestamppb.Now(), StartedTime: timestamppb.Now(),
			StartToCloseTimeout: durationpb.New(10 * time.Minute), HeartbeatTimeout: durationpb.New(100 * time.Millisecond),
		}, nil
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.shutdown:
		return &workflowservice.PollActivityTaskQueueResponse{}, nil
	}
}

func (s *drainingSDKServer) RecordActivityTaskHeartbeat(context.Context, *workflowservice.RecordActivityTaskHeartbeatRequest) (*workflowservice.RecordActivityTaskHeartbeatResponse, error) {
	select {
	case <-s.shutdown:
		s.heartbeatInDrain.Store(true)
	default:
	}
	return &workflowservice.RecordActivityTaskHeartbeatResponse{}, nil
}

func (s *drainingSDKServer) RespondActivityTaskCompleted(ctx context.Context, _ *workflowservice.RespondActivityTaskCompletedRequest) (*workflowservice.RespondActivityTaskCompletedResponse, error) {
	close(s.completion)
	select {
	case <-ctx.Done():
		s.completionAborted.Store(true)
		return nil, ctx.Err()
	case <-s.acknowledge:
		return &workflowservice.RespondActivityTaskCompletedResponse{}, nil
	}
}

func TestSDKGracefulStopRetainsActivityHeartbeatsAndCompletionTransport(t *testing.T) {
	listener := bufconn.Listen(1024 * 1024)
	defer listener.Close()
	server := grpc.NewServer()
	defer server.Stop()
	fixture := &drainingSDKServer{shutdown: make(chan struct{}), completion: make(chan struct{}), acknowledge: make(chan struct{})}
	workflowservice.RegisterWorkflowServiceServer(server, fixture)
	go func() { _ = server.Serve(listener) }()
	stopCtx, stop := context.WithCancel(context.Background())
	defer stop()
	abortCtx, abort := context.WithCancel(context.Background())
	defer abort()
	started, finish := make(chan struct{}), make(chan struct{})
	var activityCanceled atomic.Bool
	runtime := New(fixtureConfig(), func(w worker.Worker) {
		w.RegisterActivityWithOptions(func(ctx context.Context) error {
			close(started)
			ticker := time.NewTicker(10 * time.Millisecond)
			defer ticker.Stop()
			for {
				activity.RecordHeartbeat(ctx)
				select {
				case <-ctx.Done():
					activityCanceled.Store(true)
					return ctx.Err()
				case <-finish:
					return nil
				case <-ticker.C:
				}
			}
		}, activity.RegisterOptions{Name: "drain-fixture"})
	}, nil)
	runtime.dial = func(ctx context.Context, options client.Options) (client.Client, error) {
		options.ConnectionOptions.DialOptions = append(options.ConnectionOptions.DialOptions,
			grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }))
		return client.DialContext(ctx, options)
	}
	done := make(chan error, 1)
	go func() { done <- runtime.Run(stopCtx, abortCtx) }()
	awaitFixture(t, func() bool {
		select {
		case <-started:
			return runtime.Ready()
		default:
			return false
		}
	})
	stop()
	awaitFixture(t, fixture.heartbeatInDrain.Load)
	if activityCanceled.Load() || abortCtx.Err() != nil || runtime.Ready() {
		t.Fatal("graceful stop canceled activity or retained runtime readiness")
	}
	close(finish)
	awaitFixture(t, func() bool {
		select {
		case <-fixture.completion:
			return true
		default:
			return false
		}
	})
	select {
	case err := <-done:
		t.Fatalf("runtime closed before exact activity completion RPC was acknowledged: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	close(fixture.acknowledge)
	select {
	case err := <-done:
		if err != nil || fixture.completionAborted.Load() || activityCanceled.Load() {
			t.Fatalf("activity lost during drain: err=%v transportCanceled=%v activityCanceled=%v", err, fixture.completionAborted.Load(), activityCanceled.Load())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("SDK did not finish after activity completion acknowledgement")
	}
}

func TestRuntimeHardAbortCancelsActivitiesDuringGracefulStop(t *testing.T) {
	stopCtx, stop := context.WithCancel(context.Background())
	defer stop()
	abortCtx, abort := context.WithCancel(context.Background())
	defer abort()
	stopping := make(chan context.Context, 1)
	runtime := New(fixtureConfig(), nil, nil)
	runtime.dial = func(context.Context, client.Options) (client.Client, error) { return &fixtureClient{}, nil }
	runtime.newWorker = func(_ client.Client, _ string, options worker.Options) worker.Worker {
		return &fixtureWorker{stop: func() {
			stopping <- options.BackgroundActivityContext
			<-options.BackgroundActivityContext.Done()
		}}
	}
	done := make(chan error, 1)
	go func() { done <- runtime.Run(stopCtx, abortCtx) }()
	awaitFixture(t, runtime.Ready)
	stop()
	activityCtx := <-stopping
	if activityCtx.Err() != nil {
		t.Error("graceful stop hard-canceled a running activity")
	}
	abort()
	select {
	case err := <-done:
		if err != nil || activityCtx.Err() != context.Canceled {
			t.Fatal("hard bound did not cancel the worker activity", err, activityCtx.Err())
		}
	case <-time.After(time.Second):
		t.Fatal("hard abort did not join activity cleanup")
	}
}
