import type { AssistantStatus, Message } from "@/client/api";
import { cn } from "@/lib/utils";
import { assistantStatusLabel } from "./assistant-status-label";

export function AssistantActivity({ snapshot, messages, className }: {
  snapshot?: AssistantStatus;
  messages?: Message[];
  className?: string;
}) {
  if (snapshot?.status === "online") return null;
  const label = assistantStatusLabel(snapshot);
  const origin = snapshot?.messageId && messages?.find(({ id, role }) => id === snapshot.messageId && role === "user");

  return <span role="status" className={cn("min-w-0 wrap-anywhere", className)}>
    {origin ? <button type="button" aria-label={`${label}，定位发起消息`}
      className="pointer-events-auto max-w-full rounded-sm focus-visible:outline-2 focus-visible:outline-sky-700 dark:focus-visible:outline-sky-400"
      onClick={() => {
        const message = document.getElementById(`message-${origin.id}`);
        message?.focus({ preventScroll: true });
        message?.scrollIntoView({ block: "center", behavior: window.matchMedia("(prefers-reduced-motion: reduce)").matches ? "instant" : "smooth" });
      }}>{label}</button> : label}
  </span>;
}
