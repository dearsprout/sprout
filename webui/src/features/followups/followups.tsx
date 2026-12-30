import { useCallback, useEffect, useRef, useState } from "react";
import type { FormEvent } from "react";
import { Failure, Loading } from "@/components/ui/feedback";
import { api, observeConversationEvents } from "@/client/api";
import type { FollowupSettings } from "@/client/api";
import { errorMessage, localZone } from "@/client/format";
import { Button } from "@/components/ui/button";
import { Field, FieldGroup, FieldLabel } from "@/components/ui/field";
import { FeedNotificationSetting } from "@/features/feed/feed-notifications";
import { Input } from "@/components/ui/input";

export function Followups({ sessionID }: { sessionID: string }) {
  const [saved, setSaved] = useState<FollowupSettings>();
  const [edits, setEdits] = useState<Partial<FollowupSettings>>({});
  const [reading, setReading] = useState(false);
  const [readFailed, setReadFailed] = useState(false);
  const [signal, setSignal] = useState("");
  const [pending, setPending] = useState<"settings" | "event">();
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const readRequest = useRef<AbortController>(undefined);
  const actionRequest = useRef<AbortController>(undefined);
  const refreshAfterAction = useRef(false);
  const settings = saved && { ...saved, ...edits };

  const refresh = useCallback(async (replace = false) => {
    if (actionRequest.current) {
      refreshAfterAction.current = true;
      return;
    }
    if (readRequest.current && !replace) return;
    readRequest.current?.abort();
    const controller = new AbortController();
    readRequest.current = controller;
    setReading(true);
    try {
      const value = await api.settings(sessionID, AbortSignal.any([controller.signal, AbortSignal.timeout(8000)]));
      if (controller.signal.aborted) return;
      setSaved(value);
      setReadFailed(false);
    } catch {
      if (!controller.signal.aborted) setReadFailed(true);
    } finally {
      if (readRequest.current === controller) {
        readRequest.current = undefined;
        setReading(false);
      }
    }
  }, [sessionID]);

  useEffect(() => {
    const stop = observeConversationEvents(sessionID, () => {}, (connected) => {
      if (connected) void refresh(true);
    });
    const foreground = () => { if (!document.hidden) void refresh(); };
    window.addEventListener("online", foreground);
    document.addEventListener("visibilitychange", foreground);
    void refresh();
    return () => {
      stop();
      window.removeEventListener("online", foreground);
      document.removeEventListener("visibilitychange", foreground);
      readRequest.current?.abort();
      readRequest.current = undefined;
      actionRequest.current?.abort();
      actionRequest.current = undefined;
      refreshAfterAction.current = false;
    };
  }, [refresh, sessionID]);

  function edit<K extends keyof FollowupSettings>(field: K, value: FollowupSettings[K]) {
    setEdits((previous) => {
      const next = { ...previous };
      if (value === (saved?.[field] ?? "")) delete next[field];
      else next[field] = value;
      return next;
    });
  }

  async function submit(kind: "settings" | "event", action: (signal: AbortSignal) => Promise<string>) {
    if (actionRequest.current) return;
    const controller = new AbortController();
    actionRequest.current = controller;
    setPending(kind);
    setError("");
    setNotice("");
    try {
      const message = await action(controller.signal);
      if (!controller.signal.aborted) setNotice(message);
    } catch (failure) {
      if (!controller.signal.aborted) setError(errorMessage(failure));
    } finally {
      if (actionRequest.current === controller) {
        actionRequest.current = undefined;
        setPending(undefined);
        if (refreshAfterAction.current) {
          refreshAfterAction.current = false;
          void refresh();
        }
      }
    }
  }

  async function save(event: FormEvent) {
    event.preventDefault();
    if (!settings || readRequest.current || readFailed) return;
    if (Boolean(settings.quietFrom) !== Boolean(settings.quietTo)) {
      setError("请同时设置安静时段的开始和结束时间。");
      return;
    }
    const next = { ...settings, timeZone: settings.timeZone?.trim() || localZone };
    await submit("settings", async (requestSignal) => {
      const value = await api.saveSettings(sessionID, next, requestSignal);
      requestSignal.throwIfAborted();
      setSaved(value);
      setEdits({});
      return "跟进偏好已保存";
    });
  }

  async function sendEvent(event: FormEvent) {
    event.preventDefault();
    const text = signal.trim();
    if (!text) return;
    await submit("event", async (requestSignal) => {
      await api.sendEvent(sessionID, text, requestSignal);
      requestSignal.throwIfAborted();
      setSignal("");
      return "事件已提交";
    });
  }

  return (
    <div className="min-w-0">
      <div className="flex w-full min-w-0 flex-col gap-4">
        <FeedNotificationSetting />
        <header className="flex flex-col gap-1">
          <h1 className="text-[16px] leading-[22px] font-medium">跟进设置</h1>
          <p id="followups-delivery-help" className="text-[13px] leading-[18px] text-[#00040996] dark:text-[#adadad]">安静时段内，提醒和跟进结果会等候送达。关闭主动跟进后，新的检查结果会静默，提醒和其他待送达消息会暂停投递。</p>
        </header>
        {readFailed && <div className="flex flex-col items-start gap-2">
          <Failure message={saved ? "跟进偏好未能更新，当前显示上次读取的设置。" : "无法读取跟进偏好，请重试。"} />
          <Button type="button" variant="secondary" disabled={reading || Boolean(pending)} onClick={() => void refresh()}>
            重试读取跟进偏好
          </Button>
        </div>}
        {error && <Failure message={error} />}
        {notice && <p role="status" className="text-sm text-[#00040996] dark:text-[#adadad]">{notice}</p>}
        {settings ? (
          <form onSubmit={(event) => void save(event)} className="flex flex-col gap-4 rounded-[18px] border border-black/10 dark:border-white/14 bg-[#f3f4f5] dark:bg-[#2c2c2e] p-3">
            <FieldGroup className="gap-4">
              <Field orientation="horizontal">
                <input
                  className="size-4 accent-[#111112]"
                  id="followups-enabled"
                  type="checkbox"
                  aria-describedby="followups-delivery-help"
                  checked={settings.followups}
                  disabled={pending === "settings"}
                  onChange={(event) => edit("followups", event.target.checked)}
                />
                <FieldLabel htmlFor="followups-enabled">允许主动跟进</FieldLabel>
              </Field>
              <div className="grid gap-3">
                <Field>
                  <FieldLabel htmlFor="followups-start">安静时段开始</FieldLabel>
                  <Input className="w-full min-w-0" id="followups-start" type="time" value={settings.quietFrom ?? ""}
                    disabled={pending === "settings"} onChange={(event) => edit("quietFrom", event.target.value)} />
                </Field>
                <Field>
                  <FieldLabel htmlFor="followups-end">安静时段结束</FieldLabel>
                  <Input className="w-full min-w-0" id="followups-end" type="time" value={settings.quietTo ?? ""}
                    disabled={pending === "settings"} onChange={(event) => edit("quietTo", event.target.value)} />
                </Field>
              </div>
              <Field>
                <FieldLabel htmlFor="followups-zone">时区</FieldLabel>
                <Input id="followups-zone" value={settings.timeZone ?? ""} placeholder={localZone}
                  disabled={pending === "settings"} onChange={(event) => edit("timeZone", event.target.value)} />
              </Field>
            </FieldGroup>
            <div><Button type="submit" disabled={reading || readFailed || Boolean(pending)}>{pending === "settings" ? "保存中" : "保存偏好"}</Button></div>
          </form>
        ) : !readFailed && <Loading label="正在读取跟进偏好" />}
        <form onSubmit={(event) => void sendEvent(event)} className="flex flex-col gap-3">
          <h2 className="text-base font-semibold">测试事件</h2>
          <p className="text-[13px] leading-[18px] text-[#00040996] dark:text-[#adadad]">向当前会话提交一条事件，验证跟进规则。</p>
          <Field>
            <FieldLabel htmlFor="event-text">事件内容</FieldLabel>
            <Input id="event-text" value={signal} maxLength={2000} onChange={(event) => setSignal(event.target.value)} required />
          </Field>
          <div><Button variant="outline" type="submit" disabled={Boolean(pending) || !signal.trim()}>{pending === "event" ? "提交中" : "提交事件"}</Button></div>
        </form>
      </div>
    </div>
  );
}
