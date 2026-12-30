import { useEffect, useState } from "react";
import { api, type MessageCard, type ServiceModelRole, type ServiceModelSettings } from "@/client/api";
import { CircleCheck, Film, Image, Mic, Volume2, WandSparkles } from "@/components/ui/icons";
import { useToast } from "@/components/ui/toast";
import { localSpeechPending, localSpeechText } from "@/features/models/model-options";
import { modelLabels } from "@/features/models/use-service-models";
import { ModelSetupSheet, roleReady } from "@/features/onboarding/model-setup";
import { recheckDictation } from "@/features/voice/dictation-support";
import { cn } from "@/lib/utils";

const icons = { speech: Mic, call: Volume2, synthesis: Volume2, image: Image, video: Film } as Partial<Record<ServiceModelRole, typeof Mic>>;

/** The last read settings, so a card that scrolls back into view has its state at once. */
let known: ServiceModelSettings | undefined;

/** iOS `ModelSetupReferenceCard`: whether a role has a model; 配置 opens the choices over the chat. */
export function ModelSetupReference({ reference, radius, fill }: { reference: MessageCard; radius: string; fill?: string }) {
  const role = reference.id as ServiceModelRole;
  const [settings, setSettings] = useState(known);
  const [failed, setFailed] = useState(false);
  const [round, setRound] = useState(0);
  const [open, setOpen] = useState(false);
  const toast = useToast();

  const ready = Boolean(settings && roleReady(settings, role));
  const local = role === "speech" && localSpeechPending(settings?.localSpeech) ? settings?.localSpeech : undefined;
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    const read = () => void api.serviceModelSettings(signal).then((value) => {
      if (signal.aborted) return;
      known = value;
      setSettings(value);
      setFailed(false);
      recheckDictation();
    }, () => { if (!signal.aborted) setFailed(true); });
    const visible = () => { if (!document.hidden) read(); };
    read();
    // The model may be set anywhere else, or still be downloading.
    const timer = ready && !local ? 0 : window.setInterval(visible, local ? 2000 : 10_000);
    document.addEventListener("visibilitychange", visible);
    return () => { controller.abort(); window.clearInterval(timer); document.removeEventListener("visibilitychange", visible); };
  }, [round, ready, Boolean(local)]); // eslint-disable-line react-hooks/exhaustive-deps

  const name = modelLabels[role] ?? reference.title;
  const Icon = icons[role] ?? WandSparkles;
  const detail = local ? localSpeechText(local) : ready ? "已配置" : !settings && failed ? "暂时无法读取" : "还没有配置模型";
  const button = "flex min-h-9 w-full items-center justify-center rounded-full bg-white/48 px-4 text-[15px] leading-5 font-medium transition-opacity hover:bg-white/70 focus-visible:outline-2 focus-visible:outline-sky-700 active:opacity-60 dark:bg-white/10 dark:hover:bg-white/15 dark:focus-visible:outline-sky-400";
  return <li data-slot="model-setup-reference" style={{ borderRadius: radius, backgroundColor: fill }}
    className={cn("flex w-60 max-w-full min-w-0 flex-col gap-3 p-4 text-start text-[#111112] dark:text-[#f4f4f4]", !fill && "bg-[#eaeaec] dark:bg-[#1f1f1f]")}>
    <span className="flex min-w-0 items-center gap-3">
      <span className="grid size-11 shrink-0 place-items-center rounded-[10.5px] bg-white dark:bg-white/10"><Icon aria-hidden="true" className="size-[22px]" /></span>
      <span className="flex min-w-0 flex-1 flex-col gap-[3px]">
        <span className="text-[15px] leading-5 font-medium wrap-anywhere">{name}</span>
        <span role="status" className="text-[13px] leading-[18px] text-[#676c6c] dark:text-[#adadad]">{detail}</span>
      </span>
      {ready && !local && <CircleCheck aria-hidden="true" className="size-5 shrink-0 text-[#248a3d] dark:text-[#30d158]" />}
    </span>
    {settings && !ready && !local ? <button type="button" aria-label={`配置${name}`} data-testid="model-setup-card" className={button} onClick={() => setOpen(true)}>配置</button>
      : !settings && failed && <button type="button" className={button} onClick={() => setRound(value => value + 1)}>重新读取</button>}
    {open && <ModelSetupSheet role={role} close={() => setOpen(false)} saved={(notice) => {
      setRound(value => value + 1);
      toast.show(notice);
    }} />}
    {toast.view}
  </li>;
}
