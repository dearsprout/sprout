import { APIError, api } from "@/client/api";
import type { Session } from "@/client/api";

export async function readPrimarySession(signal: AbortSignal): Promise<Session> {
  const session = await api.primarySession(signal).catch((failure: unknown) => {
    if (failure instanceof APIError && failure.code === "not_found") {
      return api.ensurePrimarySession(signal);
    }
    throw failure;
  });
  if (!session?.id || session.kind !== "chat" || session.isPrimary !== true || session.archived) {
    throw new Error("服务返回的主聊天无效。");
  }
  return session;
}
