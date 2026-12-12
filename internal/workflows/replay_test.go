package workflows

import (
	"path/filepath"
	"testing"

	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
)

// These histories were captured from aa491a0's registered workflows against an
// isolated Temporal dev server with fixture Activities, before changing them.
func TestProductionWorkflowsReplayLegacyHistories(t *testing.T) {
	paths, err := filepath.Glob("testdata/legacy-*.json")
	if err != nil || len(paths) != 6 {
		t.Fatalf("representative legacy histories missing: %v, %v", paths, err)
	}
	for _, path := range paths {
		t.Run(filepath.Base(path), func(t *testing.T) {
			replayer := worker.NewWorkflowReplayer()
			replayer.RegisterWorkflowWithOptions(StationPreparation, workflow.RegisterOptions{Name: StationPreparationName})
			replayer.RegisterWorkflowWithOptions(Dialogue, workflow.RegisterOptions{Name: DialogueName})
			if err := replayer.ReplayWorkflowHistoryFromJSONFile(quietSDKLogger{}, path); err != nil {
				t.Fatal("registered workflow no longer replays retained history", err)
			}
		})
	}
}

func TestProductionReplayDetectsIncompatibleCommands(t *testing.T) {
	replayer := worker.NewWorkflowReplayer()
	replayer.RegisterWorkflowWithOptions(func(ctx workflow.Context, ref OperationRef) (StepResult, error) {
		var result StepResult
		err := workflow.ExecuteActivity(legacyStageContext(ctx, ref), RecordPublicationName, ref).Get(ctx, &result)
		return result, err
	}, workflow.RegisterOptions{Name: StationPreparationName})
	if err := replayer.ReplayWorkflowHistoryFromJSONFile(quietSDKLogger{}, "testdata/legacy-ready-station.json"); err == nil {
		t.Fatal("negative control: replay accepted a changed first Activity")
	}
}
