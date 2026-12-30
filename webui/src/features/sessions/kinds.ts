import { GitFork, MessageCircle, SquareStack } from "@/components/ui/icons";
import type { Session, SessionKind } from "@/client/api";
import { term } from "@/lib/skin-theme";

export const sidebarSessionGroups = [
  { kind: "app", get label() { return term.app; }, icon: SquareStack, get empty() { return `暂无${term.app}`; } },
  { kind: "side_chat", label: "旁聊", icon: GitFork, empty: "暂无旁聊" },
] as const;

export const sessionGroups = [
  { kind: "chat", label: "对话", icon: MessageCircle, empty: "暂无对话" },
  ...sidebarSessionGroups,
] as const;

export function sessionsOfKind(sessions: Session[], kind: SessionKind) {
  const group = sessions.filter((session) => (session.kind ?? "chat") === kind);
  return kind === "side_chat" ? group.sort((left, right) => Number(Boolean(right.pinned)) - Number(Boolean(left.pinned))) : group;
}

export function canForkSession(session?: Session): session is Session {
  return Boolean(session && session.kind !== "side_chat");
}
