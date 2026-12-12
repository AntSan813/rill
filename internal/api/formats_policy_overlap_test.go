package api

import (
	"context"
	"errors"
	"testing"

	"github.com/AntSan813/rill/internal/workflows"
	"go.temporal.io/sdk/temporal"
)

// Run once on the current table and once with formats-v1 temporarily removed
// to model the PR 2 worker during overlap, without changing the frozen job.
func TestFormatsV1WorkerOverlap(t *testing.T) {
	s, writer, child, spec, _, cut := frozenPolicyReceiptFixture(t, "formats-v1")
	cut.FormatReason = "One supported point from the frozen evidence."
	capture := &frozenPolicyWriter{TextProvider: writer, cut: cut}
	s.Producer.Text = capture
	result, err := s.runDialogueWorkflowStage(context.Background(), workflows.StageRef{OperationRef: workflows.OperationRef{ID: child.ID, Deadline: child.Deadline}, Stage: "draft"})
	if spec.SupportsWritingPolicy() {
		if err != nil || result.Code != "" || len(capture.requests) != 1 {
			t.Fatal("current worker did not execute its formats job", result, err, len(capture.requests))
		}
		return
	}
	var application *temporal.ApplicationError
	var code string
	if !errors.As(err, &application) || application.Details(&code) != nil || code != "configuration_changed" || application.NonRetryable() || application.Type() != "ProductionDeferred" {
		t.Fatal("v2 worker did not defer formats for retry", code, err)
	}
	if len(capture.requests) != 0 || writer.writes.Load() != 0 || writer.reviews.Load() != 0 {
		t.Fatal("unsupported policy purchased a request")
	}
}
