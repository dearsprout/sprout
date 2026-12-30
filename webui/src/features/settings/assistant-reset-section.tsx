import { useState } from "react";
import { APIError, api } from "@/client/api";
import { ConfirmSheet } from "@/components/ui/bottom-sheet";
import { applyAssistantReset } from "@/features/settings/assistant-reset";
import { term } from "@/lib/skin-theme";

/**
 * 数据控制 → 重置助理. Asks first, then sends the reset once. The request is never
 * repeated: a lost answer may belong to a reset that already ran, and sending again would start another. A completed
 * reset, from here or another device, reloads the page through the reset stream.
 */
export function AssistantResetSection({ ready }: { ready: boolean }) {
  const [confirming, setConfirming] = useState(false);
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState("");

  async function reset() {
    setConfirming(false);
    setBusy(true);
    setNotice("");
    try {
      applyAssistantReset(await api.resetAssistant());
    } catch (failure) {
      setBusy(false);
      const status = failure instanceof APIError ? failure.status : undefined;
      setNotice(status === 409 ? "助理正在重置，请稍候。"
        : status !== undefined && status !== 502 && status !== 504 ? "重置未完成，请稍后重试。"
          : "无法确认重置结果。若重置已完成，Sprout 会自动重新载入。");
    }
  }

  return <section aria-label="重置助理" className="mt-[23px]">
    <button type="button" disabled={!ready || busy} onClick={() => setConfirming(true)} data-testid="settings-reset-assistant"
      className="flex min-h-14 w-full items-center justify-between gap-3 rounded-[21px] bg-white px-[19px] py-2 text-start text-[17px] text-[#e5484d] hover:bg-stone-50 disabled:opacity-50 focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-sky-700 dark:bg-[#262626] dark:text-[#ff6369] dark:hover:bg-[#303030] dark:focus-visible:outline-sky-400">
      <span>{busy ? "正在重置助理…" : "重置助理"}</span>
      {busy && <span aria-hidden="true" className="size-4 animate-spin rounded-full border-2 border-current border-t-transparent" />}
    </button>
    <p role={notice ? "status" : undefined} className="px-[19px] pt-2 text-[13px] leading-[18px] text-stone-500 dark:text-[#adadad]">{notice || "删除全部内容并恢复初始状态，保留服务配置和网站权限。"}</p>
    {confirming && <ConfirmSheet title="重置助理？" message={`聊天、文件、${term.feed}、${term.idea}、${term.goal}、${term.app}、表情包和进行中的任务都会被删除，头像、人设和记忆恢复默认。服务配置、模型连接和网站权限会保留。\n\n此操作无法撤销。`}
      action="重置" close={() => setConfirming(false)} confirm={() => void reset()} testID="settings-reset-assistant-confirm" />}
  </section>;
}
