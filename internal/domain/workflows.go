package domain

import (
	"encoding/json"
	"time"
)

const MaxWorkflowGenerations = 3

const (
	WorkflowStatusPending     = "pending"
	WorkflowStatusRunning     = "running"
	WorkflowStatusWaiting     = "waiting"
	WorkflowStatusReady       = "ready"
	WorkflowStatusDone        = "done"
	WorkflowStatusRejected    = "rejected"
	WorkflowStatusExpired     = "expired"
	WorkflowStatusFailed      = "failed"
	WorkflowStatusInterrupted = "interrupted"
	WorkflowStatusCanceled    = "canceled"
	WorkflowStatusSuperseded  = "superseded"
)

func ClosedWorkflowStatuses() []string {
	return []string{WorkflowStatusReady, WorkflowStatusDone, WorkflowStatusRejected, WorkflowStatusExpired, WorkflowStatusFailed, WorkflowStatusInterrupted, WorkflowStatusCanceled, WorkflowStatusSuperseded}
}

func WorkflowStatusClosed(status string) bool {
	for _, closed := range ClosedWorkflowStatuses() {
		if status == closed {
			return true
		}
	}
	return false
}

// Old failed receipts retain their persisted shape while adopting the same
// domain outcomes as newly completed executions.
func WorkflowRejected(status, code string) bool {
	if status == WorkflowStatusRejected {
		return true
	}
	return status == WorkflowStatusFailed && (code == "editorial_review_rejected" || code == "review_rejected" || code == "dialogue_invalid")
}

func WorkflowRetryable(status, code string) bool {
	return WorkflowStatusClosed(status) && status != WorkflowStatusReady && status != WorkflowStatusDone && !WorkflowRejected(status, code)
}

func WorkflowWaiting(status string) bool {
	return status == WorkflowStatusWaiting
}

// WorkflowOperation is a private receipt for one server-owned, frozen request.
// Inputs and results may contain unpublished evidence. API responses must use
// their own authorized projection rather than serializing this record.
type WorkflowOperation struct {
	ID              string          `json:"id"`
	BaseID          string          `json:"base_id,omitempty"`
	ReceiptID       string          `json:"receipt_id,omitempty"`
	Generation      int             `json:"generation,omitempty"`
	RetryRequestID  string          `json:"retry_request_id,omitempty"`
	Kind            string          `json:"kind"`
	StationID       string          `json:"station_id"`
	ResourceID      string          `json:"resource_id"`
	SettingsVersion int             `json:"settings_version,omitempty"`
	Background      bool            `json:"background,omitempty"`
	Status          string          `json:"status"`
	Stage           string          `json:"stage,omitempty"`
	Code            string          `json:"code,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
	Deadline        time.Time       `json:"deadline"`
	RetryAt         time.Time       `json:"retry_at,omitempty"`
	UpdatedAt       time.Time       `json:"updated_at"`
	Input           json.RawMessage `json:"input"`
	Result          json.RawMessage `json:"result,omitempty"`
}

// WorkflowStage retains the business effect of one orchestration activity.
// Claim fences an abandoned execution; Attempts counts admitted transports,
// including adapter retries, rather than claims or activity deliveries.
type WorkflowStage struct {
	OperationID string          `json:"operation_id"`
	Name        string          `json:"name"`
	Claim       string          `json:"claim,omitempty"`
	Status      string          `json:"status"`
	Code        string          `json:"code,omitempty"`
	Input       json.RawMessage `json:"input"`
	Output      json.RawMessage `json:"output,omitempty"`
	Attempts    int             `json:"attempts"`
	MaxAttempts int             `json:"max_attempts"`
	// RenderingPolicy is frozen with the transport allowance. Keep it outside
	// Input so older workers retain their exact stage-input compatibility.
	RenderingPolicy string    `json:"rendering_policy,omitempty"`
	UpdatedAt       time.Time `json:"updated_at"`
}
