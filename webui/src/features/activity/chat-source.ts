import { term } from "@/lib/skin-theme";

/** How a panel record names the chat it comes from: 主聊天, 旁聊：周末计划, 应用：番茄工作法. */
export function chatSource(kind?: string, title?: string) {
  if (kind !== "side_chat" && kind !== "app") return "主聊天";
  const name = kind === "app" ? term.app : "旁聊";
  return title ? `${name}：${title}` : name;
}
