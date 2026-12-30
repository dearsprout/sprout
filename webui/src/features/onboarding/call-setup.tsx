import { useRef, useState } from "react";
import { api, type ServiceModelSettings } from "@/client/api";
import { useToast } from "@/components/ui/toast";
import { compatibleVoice } from "@/features/voice/capabilities";
import { needsHTTPS } from "@/features/voice/https-help";
import { ModelSetupSheet, roleReady } from "./model-setup";

/**
 * Before a call the service cannot take: `prepare` opens the choices for the call's model when there is none, and
 * answers whether the call can start. The model may have been set on another device since this page read it;
 * `modelsRead` gets the settings read here.
 */
export function useCallSetup(modelsRead: (settings: ServiceModelSettings) => void) {
  const [open, setOpen] = useState(false);
  const checking = useRef(false);
  const toast = useToast();

  async function prepare() {
    if (checking.current) return false;
    checking.current = true;
    const signal = AbortSignal.timeout(15_000);
    try {
      const settings = await api.serviceModelSettings(signal);
      if (!roleReady(settings, "call")) {
        setOpen(true);
        return false;
      }
      modelsRead(settings);
      const capability = await api.voiceCapabilities(signal);
      if (capability.available && compatibleVoice(capability)) return true;
      toast.show("语音通话暂不可用，请稍后重试。");
    } catch {
      toast.show("暂时无法读取通话配置，请稍后重试。");
    } finally {
      checking.current = false;
    }
    return false;
  }

  const view = <>
    {toast.view}
    {open && <ModelSetupSheet role="call" close={() => setOpen(false)} saved={(notice) => {
      toast.show(notice);
      needsHTTPS();
      void api.serviceModelSettings(AbortSignal.timeout(15_000)).then(modelsRead, () => undefined);
    }} />}
  </>;
  return { prepare, view };
}
