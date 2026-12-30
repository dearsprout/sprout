import { useAppAccent } from "@/features/apps/app-accent";
import { useEffect, useRef, useState } from "react";
import { Failure } from "@/components/ui/feedback";
import { api, APIError } from "@/client/api";
import type { AppPublication } from "@/client/api";
import { Button } from "@/components/ui/button";
import { useBrowserDark } from "@/lib/browser-theme";
import { cn } from "@/lib/utils";
import { AppPending, useAppInsets, useAppReveal } from "./app-frame-shell";
import type { AppInsets } from "./app-frame-shell";
import { term } from "@/lib/skin-theme";

/**
 * A static app, on the surface the phone workspace or the desktop's app page gives it, like a dynamic app
 * (R5-UI-11). The verified publication fills the surface and pads its content by the bars over it (`sprout.app.insets`).
 */
export function PublishedApp({ publication }: { publication: AppPublication }) {
  const [attempt, setAttempt] = useState(0);
  return <div className="relative min-h-0 flex-1">
    <h2 className="sr-only">{publication.title}</h2>
    <PublicationPreview key={attempt} appID={publication.appId} version={publication.version}
      retry={() => setAttempt((previous) => previous + 1)} />
  </div>;
}

type PreviewState = "checking" | "opening" | "ready" | { error: string };
const failed = () => `暂时无法读取${term.app}预览，请重试。`;

function PublicationPreview({ appID, version, retry }: { appID: string; version: string; retry: () => void }) {
  const [state, setState] = useState<PreviewState>("checking");
  const frame = useRef<HTMLIFrameElement>(null);
  const dark = useBrowserDark();
  const accent = useAppAccent();
  const insets = useAppInsets();
  const ready = state === "ready";
  const revealed = useAppReveal(frame, appID, ready);
  useEffect(() => {
    if (ready) frame.current?.contentWindow?.postMessage({ type: "sprout.app.theme", accent, theme: dark ? "dark" : "light" }, "*");
  }, [ready, dark, accent]);
  useEffect(() => {
    if (ready) frame.current?.contentWindow?.postMessage({ type: "sprout.app.insets", ...insets.value } satisfies { type: string } & AppInsets, "*");
  }, [ready, insets.value]);
  useEffect(() => {
    const controller = new AbortController();
    void api.checkAppPublication(appID, version, AbortSignal.any([controller.signal, AbortSignal.timeout(10_000)]))
      .then(() => { if (!controller.signal.aborted) setState("opening"); })
      .catch((failure: unknown) => {
        if (controller.signal.aborted) return;
        const missing = failure instanceof APIError && failure.status === 404;
        setState({ error: missing ? `这个${term.app}的发布件已不可用。` : failed() });
      });
    return () => controller.abort();
  }, [appID, version]);

  useEffect(() => {
    if (state !== "opening") return;
    const timer = window.setTimeout(() => setState({ error: failed() }), 10_000);
    return () => window.clearTimeout(timer);
  }, [state]);

  return <div aria-busy={!revealed && typeof state !== "object"} className="absolute inset-0">
    {insets.probes}
    {typeof state === "object" && <div className="relative z-10 flex flex-col items-center gap-2 px-5 pt-[calc(var(--sprout-app-top,0px)+12px)]">
      <Failure message={state.error} />
      <Button type="button" variant="glass" size="sm" onClick={retry}>重试读取预览</Button>
    </div>}
    {!revealed && typeof state !== "object" && <AppPending />}
    {(state === "opening" || ready) && <iframe
      ref={frame}
      title={`${term.app}发布件`}
      src={api.appPublicationURL(appID, version)}
      sandbox="allow-scripts"
      referrerPolicy="no-referrer"
      className={cn("absolute inset-0 block size-full border-0 transition-opacity duration-200", !revealed && "opacity-0")}
      onLoad={() => setState((current) => current === "opening" ? "ready" : current)}
      onError={() => setState({ error: failed() })}
    />}
  </div>;
}
