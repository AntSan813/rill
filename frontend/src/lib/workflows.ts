// Mirror internal/domain/workflows.go so retained operation receipts keep the
// same outcome semantics across server and listener releases.
export const workflowStatuses = ["pending", "running", "waiting", "ready", "done", "rejected", "expired", "failed", "interrupted", "canceled", "superseded"] as const;
export type WorkflowStatus = typeof workflowStatuses[number];
export const maxWorkflowGenerations = 3;

export function workflowStatusClosed(status?: string): boolean {
  return ["ready", "done", "rejected", "expired", "failed", "interrupted", "canceled", "superseded"].includes(status || "");
}

export function workflowRejected(status?: string, code?: string): boolean {
  return status === "rejected" || status === "failed" && ["editorial_review_rejected", "review_rejected", "dialogue_invalid"].includes(code || "");
}

export function workflowRetryable(status?: string, code?: string): boolean {
  return workflowStatusClosed(status) && status !== "ready" && status !== "done" && !workflowRejected(status, code);
}

export function workflowWaiting(status?: string): boolean {
  return status === "waiting";
}
