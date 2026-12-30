import { ChevronRight, MessageCircle } from "@/components/ui/icons";
import { useEffect, useState } from "react";
import { api, type MessageChannel } from "@/client/api";
import { errorMessage } from "@/client/format";
import { Button } from "@/components/ui/button";
import type { ServiceStatus } from "@/features/connection/use-service-connection";

export function MessageChannels({ channelID, serviceStatus, onOpen }: {
  channelID?: string;
  serviceStatus: ServiceStatus;
  onOpen: (channel: MessageChannel) => void;
}) {
  const [items, setItems] = useState<MessageChannel[]>();
  const [error, setError] = useState("");
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    if (serviceStatus === "checking") return;
    const controller = new AbortController();
    const { signal } = controller;
    setItems(undefined);
    setError("");
    const result = channelID
      ? api.channel(channelID, signal).then((item) => [item])
      : api.channels(signal);
    void result.then((snapshot) => {
      if (!signal.aborted) setItems(snapshot);
    }).catch((failure) => {
      if (!signal.aborted) setError(errorMessage(failure));
    });
    return () => controller.abort();
  }, [channelID, serviceStatus, attempt]);

  return (
    <section className="flex flex-col gap-4" aria-label="消息渠道内容">
      {!channelID && <p data-testid="channel-directory-description" className="px-3 text-[15px] leading-6 text-stone-600 dark:text-[#adadad]">在其他消息应用中与 Sprout 聊天。</p>}
      {error ? (
        <div className="flex flex-col items-start gap-2 rounded-[21px] bg-white dark:bg-[#262626] p-4">
          <p role="alert">消息渠道加载失败。{error}</p>
          <Button type="button" variant="secondary" onClick={() => setAttempt((value) => value + 1)}>重试</Button>
        </div>
      ) : items === undefined ? (
        <p role="status" className="px-2 text-[15px] text-stone-600 dark:text-[#adadad]">正在读取消息渠道</p>
      ) : items.length === 0 ? (
        <p className="rounded-[21px] bg-white dark:bg-[#262626] p-4 text-[15px] text-stone-600 dark:text-[#adadad]">当前实例未安装消息渠道。</p>
      ) : channelID ? (
        <div className="divide-y divide-black/8 rounded-[21px] bg-white px-4 dark:divide-white/12 dark:bg-[#262626]">
          {items.map((channel) => (
            <article key={channel.id} className="py-3">
              <ChannelRow channel={channel} />
              {channel.description && <p className="pt-2 text-[15px] text-stone-600 dark:text-[#adadad]">{channel.description}</p>}
            </article>
          ))}
        </div>
      ) : <ChannelDirectory items={items} onOpen={onOpen} />}
    </section>
  );
}

function ChannelDirectory({ items, onOpen }: { items: MessageChannel[]; onOpen: (channel: MessageChannel) => void }) {
  const groups = [
    { id: "available", title: "可用", channels: items.filter((item) => item.status !== "linked" && item.available && item.status !== "unavailable") },
    { id: "linked", title: "已连接", channels: items.filter((item) => item.status === "linked") },
    { id: "unavailable", title: "不可用", channels: items.filter((item) => item.status !== "linked" && (!item.available || item.status === "unavailable")) },
  ];
  return (
    <div className="flex flex-col gap-5">
      {groups.filter(({ channels }) => channels.length > 0).map(({ id, title, channels }) => (
        <section key={id} aria-label={`${title}消息渠道`} data-testid={`channel-directory-${id}`} className="flex flex-col gap-2">
          <h2 className="px-3 text-sm font-semibold text-stone-600 dark:text-[#adadad]">{title}</h2>
          <div className="divide-y divide-black/8 rounded-[21px] bg-white px-4 dark:divide-white/12 dark:bg-[#262626]">
            {channels.map((channel) => (
              <button key={channel.id} type="button" data-channel-id={channel.id} onClick={() => onOpen(channel)}
                className="flex min-h-14 w-full items-center gap-2 text-start hover:bg-stone-50 dark:hover:bg-[#303030] focus-visible:rounded-md focus-visible:outline-2 focus-visible:outline-sky-700 dark:focus-visible:outline-sky-400">
                <ChannelRow channel={channel} />
                <ChevronRight aria-hidden="true" className="size-4 shrink-0 text-stone-500 dark:text-[#adadad] rtl:rotate-180" />
              </button>
            ))}
          </div>
        </section>
      ))}
    </div>
  );
}

function ChannelRow({ channel }: { channel: MessageChannel }) {
  const labels = { linked: "已连接", link_pending: "连接中", unlinked: "未连接", unavailable: "不可用" };
  const label = channel.status === "linked" && channel.connectionState === "reconnecting"
    ? "重连中" : labels[channel.status] ?? "状态未知";
  return (
    <div className="flex min-w-0 flex-1 items-center gap-3">
      <MessageCircle className="size-5 shrink-0 text-sky-700 dark:text-sky-300" aria-hidden="true" />
      <span className="min-w-0 flex-1 wrap-anywhere">{channel.name}</span>
      <span className="shrink-0 text-sm text-stone-600 dark:text-[#adadad]">{channel.available ? label : "不可用"}</span>
    </div>
  );
}
