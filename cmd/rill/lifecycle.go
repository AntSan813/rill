package main

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/AntSan813/rill/internal/api"
)

type workflowRunner interface {
	Run(context.Context, context.Context) error
}

func runBackground(ctx, abort context.Context, service *api.Server, runtime workflowRunner, interval time.Duration, initialize func(context.Context) error) error {
	if err := service.Store.RecoverCreatorGenerations(ctx, time.Now().UTC()); err != nil {
		return err
	}
	if err := service.Store.RecoverStationSuggestions(ctx, time.Now().UTC()); err != nil {
		return err
	}
	if initialize != nil {
		if err := initialize(ctx); err != nil {
			return err
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	workflowDone, dispatchDone := make(chan error, 1), make(chan struct{})
	recoveryDone := make(chan struct{})
	insightsDone := make(chan struct{})
	go func() {
		defer close(insightsDone)
		service.Store.RunInsightRollups(ctx, time.Now, func(err error) {
			if service.Logger != nil {
				service.Logger.Error("insight rollup failed", "error", err)
			}
		})
	}()
	go func() {
		defer close(recoveryDone)
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				// A retiring HTTP process may die after this leader acquired its
				// term. Recover its now-expired request receipts as well; live
				// jobs on either process remain protected by their capacity rows.
				if err := service.Store.RecoverCreatorGenerations(ctx, time.Now().UTC()); err != nil && service.Logger != nil {
					service.Logger.Error("creator receipt recovery failed", "error", err)
				}
				if err := service.Store.RecoverStationSuggestions(ctx, time.Now().UTC()); err != nil && service.Logger != nil {
					service.Logger.Error("station receipt recovery failed", "error", err)
				}
			}
		}
	}()
	go func() { workflowDone <- runtime.Run(ctx, abort) }()
	go func() { defer close(dispatchDone); service.RunWorkflowDispatch(ctx) }()
	newsDone := service.StartNews(ctx, interval)
	<-ctx.Done()
	<-newsDone
	<-dispatchDone
	<-recoveryDone
	<-insightsDone
	workflowErr := <-workflowDone
	if service.Audio != nil {
		// The canceled acquisition/preparation loops can stop waiting before a
		// detached provider transport finishes cleanup. Join those jobs before
		// the leader releases its term; request-owned jobs retain their lifetime.
		return errors.Join(workflowErr, service.Audio.WaitBackground(context.Background()))
	}
	return workflowErr
}

func drain(service *api.Server, servers []*http.Server, stopBackground context.CancelFunc, backgroundDone <-chan struct{}, abortAudio context.CancelFunc, bound time.Duration) error {
	service.BeginDrain()
	deadline, cancel := context.WithTimeout(context.Background(), bound)
	defer cancel()
	stopBackground()
	select {
	case <-backgroundDone:
	case <-deadline.Done():
	}
	var wg sync.WaitGroup
	for _, server := range servers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := server.Shutdown(deadline); err != nil {
				_ = server.Close()
			}
		}()
	}
	wg.Wait()
	var audioErr error
	if service.Audio != nil {
		audioErr = service.Audio.Wait(deadline)
	}
	abortAudio()
	if deadline.Err() != nil {
		// Cancellation has now reached HTTP and detached recording jobs. Leave
		// their bounded receipt/usage cleanup a small margin before Store.Close.
		cleanup, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		if service.Audio != nil {
			_ = service.Audio.Wait(cleanup)
		}
		select {
		case <-backgroundDone:
		case <-cleanup.Done():
		}
		return deadline.Err()
	}
	return errors.Join(audioErr, deadline.Err())
}
