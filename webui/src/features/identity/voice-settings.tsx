import { LoaderCircle, Square } from "lucide-react";
import { Check, Play } from "@/components/ui/icons";
import { useCallback, useEffect, useRef, useState } from "react";
import { Failure, Loading } from "@/components/ui/feedback";
import { APIError, api } from "@/client/api";
import type { VoiceCatalog, VoiceOption } from "@/client/api";
import { errorMessage } from "@/client/format";
import { SettingsGroup, settingsAction, settingsMessage, settingsSecondary } from "@/components/ui/settings-group";
import { cn } from "@/lib/utils";

function previewURL(option: VoiceOption) {
  if (option.preview?.mediaType !== "audio/mpeg") return undefined;
  try {
    const url = new URL(option.preview.url, window.location.origin);
    if (url.origin === window.location.origin && url.pathname === `/api/v1/voice/catalog/${encodeURIComponent(option.id)}/preview`
        && !url.username && !url.password && !url.search && !url.hash) return url.href;
  } catch { /* Old and incomplete catalogs omit the preview control. */ }
  return undefined;
}

export function VoiceSettings({ serviceReady, serviceAddress }: { serviceReady: boolean; serviceAddress: string }) {
  const [catalog, setCatalog] = useState<VoiceCatalog>();
  const [capability, setCapability] = useState<boolean>();
  const [loading, setLoading] = useState(true);
  /** The voice being saved; null while the default is restored. */
  const [saving, setSaving] = useState<string | null>();
  const [all, setAll] = useState(false);
  const [loadError, setLoadError] = useState("");
  const [saveError, setSaveError] = useState("");
  const [previewError, setPreviewError] = useState("");
  const [preview, setPreview] = useState<{ id: string; loading: boolean }>();
  const [retry, setRetry] = useState(0);
  const loads = useRef<AbortController>(null);
  const writing = useRef(false);
  const audio = useRef<HTMLAudioElement>(null);
  const playback = useRef<{ player: HTMLAudioElement; events: AbortController }>(null);

  const releasePreview = useCallback(() => {
    const current = playback.current;
    playback.current = null;
    if (!current) return;
    current.events.abort();
    current.player.pause();
    current.player.removeAttribute("src");
    current.player.load();
  }, []);

  const stopPreview = useCallback(() => { releasePreview(); setPreview(undefined); }, [releasePreview]);

  useEffect(() => {
    stopPreview();
    setPreviewError("");
    window.addEventListener("pagehide", releasePreview);
    return () => { releasePreview(); window.removeEventListener("pagehide", releasePreview); };
  }, [releasePreview, stopPreview, serviceAddress]);

  useEffect(() => { if (!serviceReady) stopPreview(); }, [serviceReady, stopPreview]);

  useEffect(() => {
    if (preview && !catalog?.voices.some((option) => option.id === preview.id && previewURL(option))) stopPreview();
  }, [catalog, preview, stopPreview]);

  useEffect(() => {
    function refresh() {
      if (document.visibilityState !== "visible" || writing.current) return;
      loads.current?.abort();
      const controller = new AbortController();
      loads.current = controller;
      setLoading(true);
      setLoadError("");
      void api.voiceCatalog(controller.signal).then((next) => {
        if (!controller.signal.aborted) setCatalog(next);
      }).catch((failure: unknown) => {
        if (controller.signal.aborted) return;
        setLoadError(failure instanceof APIError && failure.status === 404
          ? "当前服务版本未提供音色目录。"
          : "暂时无法读取音色目录。");
      }).finally(() => {
        if (!controller.signal.aborted) setLoading(false);
      });
      void api.voiceCapabilities(controller.signal).then((next) => {
        if (!controller.signal.aborted) setCapability(next?.available);
      }).catch(() => {
        if (!controller.signal.aborted) setCapability(undefined);
      });
    }

    refresh();
    document.addEventListener("visibilitychange", refresh);
    window.addEventListener("focus", refresh);
    window.addEventListener("online", refresh);
    return () => {
      loads.current?.abort();
      document.removeEventListener("visibilitychange", refresh);
      window.removeEventListener("focus", refresh);
      window.removeEventListener("online", refresh);
    };
  }, [serviceAddress, serviceReady, retry]);

  function togglePreview(option: VoiceOption) {
    const url = previewURL(option);
    const player = audio.current;
    if (!url || !player) return;
    const wasPlaying = preview?.id === option.id;
    stopPreview();
    setPreviewError("");
    if (wasPlaying) return;
    const events = new AbortController();
    playback.current = { player, events };
    setPreview({ id: option.id, loading: true });
    const fail = () => {
      if (events.signal.aborted) return;
      stopPreview();
      setPreviewError("无法播放此音色的试听，已重新读取音色目录。");
      setRetry((value) => value + 1);
    };
    player.addEventListener("ended", stopPreview, { signal: events.signal });
    player.addEventListener("error", fail, { signal: events.signal });
    player.src = url;
    void player.play().then(() => {
      if (!events.signal.aborted) setPreview({ id: option.id, loading: false });
    }).catch(fail);
  }

  async function choose(voiceId: string | null) {
    if (writing.current) return;
    stopPreview();
    setPreviewError("");
    writing.current = true;
    loads.current?.abort();
    setLoading(false);
    setSaving(voiceId);
    setSaveError("");
    try {
      const current = await api.selectVoice(voiceId);
      setCatalog((previous) => previous && { ...previous, current });
    } catch (failure) {
      const status = failure instanceof APIError ? failure.status : undefined;
      setSaveError(status === 404 ? "这项音色已从目录移除，请重新选择。"
        : status === 503 ? "音色目录暂不可用，原选择已保留。" : errorMessage(failure));
    } finally {
      writing.current = false;
      setSaving(undefined);
      setRetry((value) => value + 1);
    }
  }

  const current = catalog?.current;
  const chosen = current?.status === "available" ? current.voiceId : undefined;
  const voices = catalog?.voices ?? [];
  const leading = voices.slice(0, 5);
  const shown = all || voices.length <= 6 ? voices : [...leading, ...voices.slice(5).filter(({ id }) => id === chosen)];
  const messages = [
    catalog?.status === "empty" && "当前没有可选音色。",
    catalog?.status === "unknown" && (catalog.reason === "not_configured" ? "服务尚未配置音色。" : "暂时无法读取音色。"),
    current?.status === "unavailable" && "之前选择的音色已不可用。",
  ].filter((text): text is string => Boolean(text));
  const footer = !catalog ? undefined : voices.some(previewURL) ? "点左侧按钮试听，点名称选用。"
    : capability ? "下一次通话会使用当前选择。" : "当前服务未提供语音通话或试听。";
  return (
    <SettingsGroup title="音色" footer={footer}>
      <audio ref={audio} hidden preload="none" data-testid="voice-sample-audio" />
      {loading && !catalog && <Loading label="正在读取音色" inline className="min-h-13 justify-start" />}
      {shown.length > 0 && <div role="radiogroup" aria-label="助理音色" aria-busy={saving !== undefined}>
        {shown.map((option) => <VoiceRow key={option.id} option={option} checked={option.id === chosen} saving={saving === option.id}
          disabled={saving !== undefined || !serviceReady} choose={() => { if (option.id !== chosen || current?.source !== "stored") void choose(option.id); }}
          play={previewURL(option) ? () => togglePreview(option) : undefined}
          playing={preview?.id === option.id} loading={preview?.id === option.id && preview.loading} />)}
      </div>}
      {shown.length < voices.length && <button type="button" className={cn(settingsAction, settingsSecondary)} onClick={() => setAll(true)}>查看全部 {voices.length} 个音色</button>}
      {messages.map((text) => <p key={text} role="status" className={cn(settingsMessage, settingsSecondary)}>{text}</p>)}
      {current?.source === "stored" && <button type="button" className={settingsAction} disabled={saving !== undefined || !serviceReady} onClick={() => void choose(null)}>恢复默认音色</button>}
      {[loadError, saveError, previewError].filter(Boolean).map((text) => <div key={text} className="py-2.5"><Failure message={text} /></div>)}
      {(loadError || catalog?.status === "unknown") && <button type="button" className={settingsAction} disabled={loading || saving !== undefined}
        onClick={() => setRetry((value) => value + 1)}>重试</button>}
    </SettingsGroup>
  );
}

/** iOS `VoiceSettings.voiceRow`: the round preview button, the name over what the voice is like, and a mark on the one in use. */
function VoiceRow({ option, checked, saving, disabled, choose, play, playing, loading }: {
  option: VoiceOption; checked: boolean; saving: boolean; disabled: boolean; choose: () => void; play?: () => void; playing: boolean; loading: boolean;
}) {
  const detail = [option.description, option.language].filter(Boolean).join(" · ");
  return <div className="flex min-w-0 items-center gap-3">
    {play && <button type="button" aria-label={`${playing ? "停止试听" : "试听"} ${option.name}`} title={playing ? "停止试听" : "试听"} disabled={disabled} onClick={play}
      className="grid size-[34px] shrink-0 place-items-center rounded-full bg-black/6 outline-none hover:bg-black/10 focus-visible:ring-2 focus-visible:ring-sky-700 disabled:opacity-50 dark:bg-white/10 dark:hover:bg-white/16">
      {loading ? <LoaderCircle aria-hidden="true" className="size-4 motion-safe:animate-spin" />
        : playing ? <Square aria-hidden="true" className="size-3 fill-current" /> : <Play aria-hidden="true" className="ms-0.5 size-3.5 fill-current" />}
    </button>}
    <button type="button" role="radio" aria-checked={checked} disabled={disabled} onClick={choose}
      className="flex min-h-13 min-w-0 flex-1 items-center gap-3 rounded-[10px] py-2 text-start outline-none focus-visible:ring-2 focus-visible:ring-sky-700">
      <span className="min-w-0 flex-1 wrap-anywhere">
        <span className="block text-[16px] leading-[22px] md:text-[14px] md:leading-[18px]">{option.name}</span>
        {detail && <span className={cn("block text-[13px] leading-[18px] md:text-[12px] md:leading-4", settingsSecondary)}>{detail}</span>}
      </span>
      {saving ? <LoaderCircle aria-label="正在保存" className="size-4 shrink-0 motion-safe:animate-spin" />
        : checked && <Check aria-hidden="true" className="size-5 shrink-0" strokeWidth={2} />}
    </button>
  </div>;
}
