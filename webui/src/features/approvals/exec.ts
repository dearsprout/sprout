import type { Approval, ApprovalDecision } from "@/client/api";

export function commandMode(mode?: string): "ask" | "deny" | undefined {
  if (!mode || mode === "ask") return "ask";
  return mode === "deny" ? mode : undefined;
}

export function commandDecisions(item: Approval, order: ApprovalDecision[]) {
  return order.filter((id) => item.allowedDecisions.includes(id)
    && ((item.category !== "exec" && item.category !== "instance") || id === "allow_once" || id === "deny"));
}

export const commandScope = "只能在工作区写入，不能联网。家目录仅可统计占用，跳过隐藏目录和受保护的数据。";
