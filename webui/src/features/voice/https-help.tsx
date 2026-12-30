import { useEffect, useState } from "react";
import { api, type HTTPSStatus } from "@/client/api";
import { BottomSheet, sheetAction, sheetCancel } from "@/components/ui/bottom-sheet";
import { cn } from "@/lib/utils";

const requests = new EventTarget();

/** Pages opened over plain HTTP get no microphone. Shows the way out and answers whether that is the case here. */
export function needsHTTPS() {
  if (window.isSecureContext) return false;
  requests.dispatchEvent(new Event("ask"));
  return true;
}

/**
 * A short card; the assistant does the work in the chat (`ask` opens it with a draft), as with a post's 讨论. Once HTTPS
 * is on, the card also leads to the secure address and to the certificate this device has to trust.
 */
export function HTTPSHelp({ ask }: { ask?: (text: string) => void }) {
  const [open, setOpen] = useState(false);
  const [status, setStatus] = useState<HTTPSStatus>();
  useEffect(() => {
    const show = () => {
      setOpen(true);
      api.https(AbortSignal.timeout(8000)).then(setStatus, () => undefined);
    };
    requests.addEventListener("ask", show);
    return () => requests.removeEventListener("ask", show);
  }, []);
  if (!open) return null;
  const close = () => setOpen(false);
  const ready = status?.enabled && status.url && status.certificateUrl ? status : undefined;
  const text = ready ? "网页在 HTTPS 地址下才能使用麦克风。先在这台设备上下载并信任证书，再用 HTTPS 地址打开。"
    : "网页在 HTTPS 地址下才能使用麦克风。助理可以帮你开启，用内置证书或你自己的域名都行。";
  const secondary = cn(sheetCancel, "w-full bg-black/5 dark:bg-white/10");
  return <BottomSheet title="使用麦克风需要 HTTPS" description={text} close={close} data-testid="https-help">
    <h2 aria-hidden="true" className="text-[22px] leading-7 font-bold">使用麦克风需要 HTTPS</h2>
    <p aria-hidden="true" className="mt-2 text-[#676c6c] dark:text-[#adadad]">{text}</p>
    <div className="mt-5 flex flex-col gap-2">
      {ready && <a className={sheetAction} href={ready.certificateUrl} download>下载证书</a>}
      {ready && <a className={secondary} href={ready.url}>用 HTTPS 打开</a>}
      {ask && <button type="button" className={ready ? secondary : sheetAction} onClick={() => {
        close();
        ask(ready ? "HTTPS 已经开启，教我在这台设备上信任证书。" : "帮我开启 HTTPS，我想在网页上用麦克风。");
      }}>{ready ? "让助理教我信任证书" : "让助理帮我设置"}</button>}
      <button type="button" className={cn(sheetCancel, "w-full")} onClick={close}>取消</button>
    </div>
  </BottomSheet>;
}
