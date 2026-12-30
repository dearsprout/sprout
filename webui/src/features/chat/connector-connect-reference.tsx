import { CircleCheck, Link2 } from "@/components/ui/icons";
import { useEffect, useState } from "react";
import { api, streamConnectorUpdates, type Connector, type MessageCard } from "@/client/api";
import { useToast } from "@/components/ui/toast";
import { ConnectSheet, isConnected, offersConnection } from "@/features/connectors/connector-connect";
import { ConnectorMark } from "@/features/connectors/connector-mark";
import { cn } from "@/lib/utils";

/** The last read of each connector, so a card that scrolls back into view has its height and icon at once. */
const known = new Map<string, Connector>();

/** iOS `ConnectorConnectCard`: the connector's current state; 连接 opens the connection card over the chat. */
export function ConnectorConnectReference({ reference, radius, fill, assistant, open }: {
  reference: MessageCard;
  radius: string;
  fill?: string;
  assistant?: string;
  open: (id: string) => void;
}) {
  const [entry, setEntry] = useState(() => known.get(reference.id));
  const [failed, setFailed] = useState(false);
  const [round, setRound] = useState(0);
  const [connecting, setConnecting] = useState(false);
  const toast = useToast();
  useEffect(() => {
    let reading: AbortController | undefined;
    const refresh = () => {
      reading?.abort();
      reading = new AbortController();
      const { signal } = reading;
      void api.connector(reference.id, signal).then(row => {
        if (signal.aborted) return;
        if (row.id !== reference.id) throw new Error();
        known.set(row.id, row);
        setEntry(row);
        setFailed(false);
      }).catch(() => {
        if (!signal.aborted) setFailed(true);
      });
    };
    refresh();
    const stop = streamConnectorUpdates(refresh);
    return () => { reading?.abort(); stop(); };
  }, [reference.id, round]);

  const connected = Boolean(entry && isConnected(entry));
  const detail = connected ? "已连接" : !entry && failed ? "暂时无法读取" : "连接器";
  const button = "flex min-h-9 w-full items-center justify-center rounded-full bg-white/48 px-4 text-[15px] leading-5 font-medium transition-opacity hover:bg-white/70 focus-visible:outline-2 focus-visible:outline-sky-700 active:opacity-60 dark:bg-white/10 dark:hover:bg-white/15 dark:focus-visible:outline-sky-400";
  // 240 px wide, 16 px inset, a 44 px icon and a 36 px button.
  return <li data-slot="connector-connect-reference" style={{ borderRadius: radius, backgroundColor: fill }}
    className={cn("flex w-60 max-w-full min-w-0 flex-col gap-3 p-4 text-start text-[#111112] dark:text-[#f4f4f4]", !fill && "bg-[#eaeaec] dark:bg-[#1f1f1f]")}>
    <span className="flex min-w-0 items-center gap-3">
      {entry ? <ConnectorMark connector={entry} size={44} className="bg-white dark:bg-white/10" />
        : <span className="grid size-11 shrink-0 place-items-center rounded-[10.5px] bg-white text-[#676c6c] dark:bg-white/10 dark:text-[#adadad]"><Link2 aria-hidden="true" className="size-5" /></span>}
      <span className="flex min-w-0 flex-1 flex-col gap-[3px]">
        <span className="text-[15px] leading-5 font-medium wrap-anywhere">{entry?.name ?? reference.title}</span>
        <span role="status" className="text-[13px] leading-[18px] text-[#676c6c] dark:text-[#adadad]">{detail}</span>
      </span>
      {connected && <CircleCheck aria-hidden="true" className="size-5 shrink-0 text-[#248a3d] dark:text-[#30d158]" />}
    </span>
    {entry && !connected ? <button type="button" aria-label={`${entry.needsReauth ? "重新连接" : "连接"}，${entry.name}`} data-testid="connector-connect-card" className={button}
      onClick={() => offersConnection(entry) ? setConnecting(true) : open(reference.id)}>{entry.needsReauth ? "重新连接" : "连接"}</button>
      : !entry && failed && <button type="button" className={button} onClick={() => setRound(value => value + 1)}>重新读取</button>}
    {connecting && entry && <ConnectSheet connector={entry} assistant={assistant} close={(done) => {
      setConnecting(false);
      setRound(value => value + 1);
      if (done) toast.show(`已连接${entry.name}`);
    }} />}
    {toast.view}
  </li>;
}
