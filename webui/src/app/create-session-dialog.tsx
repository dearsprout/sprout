import { useState } from "react";
import type { FormEvent } from "react";
import { api, newRequestID } from "@/client/api";
import type { Session, SessionCreation } from "@/client/api";
import { errorMessage } from "@/client/format";
import { AlertCard } from "@/components/ui/alert-card";
import { Failure } from "@/components/ui/feedback";
import { Input } from "@/components/ui/input";
import { term } from "@/lib/skin-theme";

export function CreateSessionDialog({ input, source, close, created }: {
  input: SessionCreation;
  source?: Session;
  close: () => void;
  created: (session: Session) => Promise<"opened" | "unavailable" | "superseded">;
}) {
  const [title, setTitle] = useState("");
  const [requestID] = useState(newRequestID);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const [receipt, setReceipt] = useState<Session>();
  const [unavailable, setUnavailable] = useState(false);
  const name = input.kind === "side_chat" ? "旁聊" : term.app;
  const fromHistory = input.kind === "side_chat" && input.mode === "fork";
  const dialogTitle = fromHistory ? "从历史发起旁聊" : `新${name}`;
  const description = fromHistory
    ? `${source?.title || "当前会话"}的${input.sourceMessageId ? "历史会复制到所选消息为止。" : "现有历史会复制到旁聊。"}`
    : `为新${name}起一个便于查找的名称。`;

  async function submit(event: FormEvent) {
    event.preventDefault();
    if (saving || unavailable) return;
    setError("");
    setSaving(true);
    try {
      const session = receipt ?? await api.createSession({ ...input, id: requestID, title: title.trim() || `新${name}` });
      if (fromHistory) setReceipt(session);
      if (await created(session) === "unavailable") {
        setUnavailable(true);
        setError("这条旁聊已归档或删除。");
      }
    } catch (failure) {
      setError(errorMessage(failure));
    } finally {
      setSaving(false);
    }
  }

  return <AlertCard title={dialogTitle} message={description} close={close} locked={saving} submit={(event) => void submit(event)}
    action={unavailable ? undefined : { label: receipt ? saving ? "读取中" : "重试" : saving ? "创建中" : "创建" }}>
    <Input aria-label={`${name}名称`} value={title} onChange={(event) => setTitle(event.target.value)} maxLength={75} placeholder={`新${name}`} disabled={saving || Boolean(receipt)} autoFocus />
    {error && <Failure message={error} />}
  </AlertCard>;
}
