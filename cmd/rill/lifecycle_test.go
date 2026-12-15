package main

import (
	"context"
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/api"
	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/background"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/store"
)

func TestInsightRollupsStartOnlyInLeadershipTermAndJoinOnCancel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "insight-leadership.sqlite")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	service := &api.Server{Store: db}
	_ = service.Handler()
	probe, err := sql.Open("sqlite3", path+"?_busy_timeout=1000")
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close()
	yesterday := time.Now().UTC().AddDate(0, 0, -1).Format(time.RFC3339)
	if _, err = probe.Exec("INSERT INTO stories(id,data) VALUES('insight-lifecycle',json_object('id','insight-lifecycle','first_seen',?))", yesterday); err != nil {
		t.Fatal(err)
	}
	count := func() int {
		t.Helper()
		var n int
		if err := probe.QueryRow("SELECT COUNT(*) FROM insight_rollups").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if held, err := db.AcquireBackgroundLease(ctx, background.LeaseName, "other", time.Now(), time.Minute); err != nil || !held {
		t.Fatal(held, err)
	}
	started := make(chan struct{})
	runner := workflowRunnerFunc(func(ctx, abort context.Context) error { close(started); <-ctx.Done(); return nil })
	leader := &background.Leader{Repository: db, Owner: "insight-test", PollEvery: 5 * time.Millisecond}
	done := make(chan struct{})
	go func() {
		defer close(done)
		leader.Run(ctx, ctx, func(work, activities context.Context) error {
			return runBackground(work, activities, service, runner, 0, nil)
		})
	}()
	if count() != 0 {
		t.Fatal("HTTP initialization rolled up before leadership")
	}
	select {
	case <-started:
		t.Fatal("standby started background work")
	case <-time.After(25 * time.Millisecond):
	}
	if count() != 0 {
		t.Fatal("standby rolled up")
	}
	if err := db.ReleaseBackgroundLease(ctx, background.LeaseName, "other"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("leader did not start")
	}
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for count() == 0 {
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatal("leader did not compute rollups")
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("leader did not join canceled rollup loop")
	}
}

func TestDrainWaitsForHTTPAndAudioBeforeStoreClose(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "drain.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	channel, err := db.EnsureChannel(context.Background(), domain.DefaultChannel())
	if err != nil {
		t.Fatal(err)
	}
	audioCtx, abortAudio := context.WithCancel(context.Background())
	defer abortAudio()
	service := &api.Server{Store: db, Audio: &audio.Manager{Context: audioCtx}}
	ready := service.Handler()
	checkReady := func(want int) {
		t.Helper()
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest("GET", "/health/ready", nil)
		request.Header.Set("Authorization", "Bearer ignored-health-credential")
		ready.ServeHTTP(recorder, request)
		body := map[int]string{200: `{"status":"ready"}`, 503: `{"status":"unavailable"}`}[want]
		if recorder.Code != want || strings.TrimSpace(recorder.Body.String()) != body ||
			recorder.Header().Get("Content-Type") != "application/json" {
			t.Fatalf("readiness=%d %q %q, want %d %s", recorder.Code, recorder.Body.String(), recorder.Header().Get("Content-Type"), want, body)
		}
	}
	checkReady(503)
	service.MarkReady()
	checkReady(200)
	started, finishHTTP, finishAudio := make(chan struct{}), make(chan struct{}), make(chan struct{})
	requestResult := make(chan error, 1)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/slow" {
			ready.ServeHTTP(w, r)
			return
		}
		close(started)
		select {
		case <-finishHTTP:
		case <-r.Context().Done():
			requestResult <- r.Context().Err()
			return
		}
		_, err := db.Channel(r.Context(), channel.ID)
		requestResult <- err
		_, _ = io.WriteString(w, "complete")
	})
	server := httptest.NewServer(handler)
	defer server.Close()
	defer func() {
		select {
		case <-finishHTTP:
		default:
			close(finishHTTP)
		}
		select {
		case <-finishAudio:
		default:
			close(finishAudio)
		}
	}()
	clientResult := make(chan string, 1)
	go func() {
		response, err := server.Client().Get(server.URL + "/slow")
		if err != nil {
			clientResult <- err.Error()
			return
		}
		defer response.Body.Close()
		body, _ := io.ReadAll(response.Body)
		clientResult <- string(body)
	}()
	<-started
	if err := service.Audio.StartTask(context.Background(), "drain-task", func(ctx context.Context) error {
		select {
		case <-finishAudio:
		case <-ctx.Done():
			return ctx.Err()
		}
		_, err := db.Channel(ctx, channel.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	backgroundDone, backgroundStopped, drained := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		err := drain(service, []*http.Server{server.Config}, func() { close(backgroundStopped) }, backgroundDone, abortAudio, 3*time.Second)
		_ = db.Close()
		drained <- err
	}()
	<-backgroundStopped
	checkReady(503)
	response, err := server.Client().Get(server.URL + "/health/ready")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 503 {
		t.Fatal("draining endpoint stayed ready")
	}
	health := httptest.NewRecorder()
	ready.ServeHTTP(health, httptest.NewRequest("GET", "http://127.0.0.1:8768/health", nil))
	if health.Code != 200 {
		t.Fatal("liveness changed during drain")
	}
	close(backgroundDone)
	select {
	case err := <-drained:
		t.Fatalf("main returned during in-flight request: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	close(finishHTTP)
	if err := <-requestResult; err != nil {
		t.Fatal("store or request closed before handler completion", err)
	}
	if body := <-clientResult; body != "complete" {
		t.Fatal("in-flight request was killed", body)
	}
	select {
	case err := <-drained:
		t.Fatalf("main returned before audio finished: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	close(finishAudio)
	select {
	case err := <-drained:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("drain never finished")
	}
	if _, err := db.Channel(context.Background(), channel.ID); err == nil {
		t.Fatal("store was not closed after drain")
	}
}

func TestDrainBoundCancelsDetachedAudio(t *testing.T) {
	ctx, abort := context.WithCancel(context.Background())
	defer abort()
	service := &api.Server{Audio: &audio.Manager{Context: ctx}}
	started, stopped := make(chan struct{}), make(chan struct{})
	if err := service.Audio.StartTask(context.Background(), "bounded", func(work context.Context) error { close(started); <-work.Done(); close(stopped); return work.Err() }); err != nil {
		t.Fatal(err)
	}
	<-started
	backgroundDone := make(chan struct{})
	close(backgroundDone)
	if err := drain(service, nil, func() {}, backgroundDone, abort, 30*time.Millisecond); err != context.DeadlineExceeded {
		t.Fatalf("missing drain bound: %v", err)
	}
	select {
	case <-stopped:
	default:
		t.Fatal("timed-out recording was not canceled before storage close")
	}
}

type workflowRunnerFunc func(context.Context, context.Context) error

func (f workflowRunnerFunc) Run(stop, abort context.Context) error { return f(stop, abort) }

func TestBackgroundGracefulStopPreservesActivityLifetimeUntilCompletion(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "background.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	stopCtx, stop := context.WithCancel(context.Background())
	defer stop()
	abortCtx, abort := context.WithCancel(context.Background())
	defer abort()
	started, stopping, finish := make(chan struct{}), make(chan struct{}), make(chan struct{})
	runtime := workflowRunnerFunc(func(ctx, activities context.Context) error {
		close(started)
		<-ctx.Done()
		if activities.Err() != nil {
			t.Error("SIGTERM reached running workflow activities before completion")
		}
		close(stopping)
		<-finish
		return nil
	})
	done := make(chan error, 1)
	go func() { done <- runBackground(stopCtx, abortCtx, &api.Server{Store: db}, runtime, 0, nil) }()
	<-started
	stop()
	<-stopping
	select {
	case err := <-done:
		t.Fatalf("background leader released before running activity finished: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	close(finish)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestDrainBoundJoinsAbortedBackgroundCleanup(t *testing.T) {
	abortCtx, abort := context.WithCancel(context.Background())
	defer abort()
	cleanupAllowed, backgroundDone := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(backgroundDone)
		<-abortCtx.Done()
		<-cleanupAllowed
	}()
	done := make(chan error, 1)
	go func() { done <- drain(&api.Server{}, nil, func() {}, backgroundDone, abort, 20*time.Millisecond) }()
	<-abortCtx.Done()
	select {
	case err := <-done:
		t.Errorf("drain returned before hard-aborted background cleanup: %v", err)
		close(cleanupAllowed)
		return
	case <-time.After(30 * time.Millisecond):
	}
	close(cleanupAllowed)
	select {
	case err := <-done:
		if err != context.DeadlineExceeded {
			t.Fatal("drain bound lost", err)
		}
	case <-time.After(time.Second):
		t.Fatal("drain did not return after aborted background cleanup")
	}
}
