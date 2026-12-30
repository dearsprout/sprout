import type { AssistantStatus } from "../../client/api";

/** Second-line text for a valid server snapshot; a missing snapshot reads as unknown, never idle. */
export function assistantStatusLabel(snapshot?: AssistantStatus) {
  if (!snapshot) return "状态未知";
  if (snapshot.status === "awaiting_approval") {
    const waiting = snapshot.awaitingApprovalCount ?? 0;
    return snapshot.label + (waiting > 1 ? ` · ${waiting} 项` : "");
  }
  if (snapshot.status === "working" && typeof snapshot.activityDescription === "string" && snapshot.activityDescription.trim()) {
    return snapshot.activityDescription;
  }
  return snapshot.label;
}
