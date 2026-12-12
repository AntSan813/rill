package api

import (
	"context"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

// Exercise optional admission through the same unexported entry point without
// adding a production HTTP route or duplicating identity logic in fixtures.
func (s *Server) StartBackgroundWorkflowForTest(ctx context.Context, station, listener string) (domain.WorkflowOperation, error) {
	producer, err := s.channelProducer(ctx, station)
	if err != nil {
		return domain.WorkflowOperation{}, err
	}
	ctx = editorial.WithListeningHistory(usage.WithBackground(ctx), listener)
	selection, err := s.resolveListeningSelection(ctx, producer, listener, listener, false, editorial.ListeningOptions{RankForProduction: true})
	if err != nil {
		return domain.WorkflowOperation{}, err
	}
	if selection.Selected == nil {
		return domain.WorkflowOperation{}, store.ErrNotFound
	}
	return s.startStationWorkflow(ctx, producer, *selection.Selected, listener, false)
}

func (s *Server) DispatchPendingWorkflowsForTest(ctx context.Context) {
	s.dispatchPendingWorkflows(ctx)
}
