import { useEffect, useRef, useState } from "react";
import { Loading } from "@/components/ui/feedback";
import { api } from "@/client/api";
import type { FeedPreferences } from "@/client/api";
import { errorMessage } from "@/client/format";
import { tapHaptic } from "@/lib/haptics";
import { cn } from "@/lib/utils";
import { term } from "@/lib/skin-theme";

/** Card, buttons and the gaps after each: how far the page moves down to reveal the panel (iOS FeedPromptPanel). */
export const feedPromptReveal = 400 + 10 + 48 + 10;

/**
 * The dark editor behind the feed page. It is always dark, in light mode too. Save stays disabled until
 * the text differs from the saved prompt. Late replies after closing are ignored.
 */
const cardHeight = 400;
const gap = 10;
const buttonHeight = 48;

export function FeedPromptPanel({ open, close, saved, reveal }: {
  open: boolean;
  close: () => void;
  saved: () => void;
  /** Reports how far the page must sit below the panel's top inset. */
  reveal?: (value: number) => void;
}) {
  const [preference, setPreference] = useState<FeedPreferences>();
  const [prompt, setPrompt] = useState("");
  const [notice, setNotice] = useState("");
  const [saving, setSaving] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const field = useRef<HTMLTextAreaElement>(null);
  const card = useRef<HTMLDivElement>(null);
  const [editing, setEditing] = useState(false);
  const [height, setHeight] = useState(cardHeight);
  const latestReveal = useRef(reveal);
  latestReveal.current = reveal;

  // While editing, the card reaches down so the buttons sit one gap above the keyboard.
  useEffect(() => {
    const viewport = window.visualViewport;
    if (!open || !editing || !viewport) {
      setHeight(cardHeight);
      return;
    }
    const fit = () => {
      if (window.innerHeight - viewport.height < 120 || !card.current) {
        setHeight(cardHeight);
        return;
      }
      const top = card.current.getBoundingClientRect().top;
      setHeight(Math.max(160, Math.round(viewport.offsetTop + viewport.height - top - gap * 2 - buttonHeight)));
    };
    fit();
    viewport.addEventListener("resize", fit);
    viewport.addEventListener("scroll", fit);
    return () => {
      viewport.removeEventListener("resize", fit);
      viewport.removeEventListener("scroll", fit);
    };
  }, [open, editing]);
  useEffect(() => { latestReveal.current?.(height + gap + buttonHeight + gap); }, [height]);
  const lifetime = useRef<AbortController>(null);
  const savingNow = useRef(false);
  useEffect(() => {
    const controller = new AbortController();
    lifetime.current = controller;
    savingNow.current = false;
    setSaving(false);
    return () => controller.abort();
  }, [open]);
  const value = prompt.trim();
  const canSave = !saving && Boolean(preference) && Boolean(value) && value.length <= 4000 && value !== preference?.prompt.trim();

  useEffect(() => {
    if (!open) return;
    const controller = new AbortController();
    setNotice("");
    setPreference(undefined);
    void api.feedPreferences(AbortSignal.any([controller.signal, AbortSignal.timeout(8000)])).then((next) => {
      if (controller.signal.aborted) return;
      setPreference(next);
      setPrompt(next.prompt);
    }).catch((failure: unknown) => { if (!controller.signal.aborted) setNotice(errorMessage(failure)); });
    return () => controller.abort();
  }, [open, attempt]);

  useEffect(() => {
    if (!open) return;
    const dismiss = (event: KeyboardEvent) => { if (event.key === "Escape" && !saving) close(); };
    document.addEventListener("keydown", dismiss);
    return () => document.removeEventListener("keydown", dismiss);
  }, [open, saving, close]);

  async function save() {
    const signal = lifetime.current?.signal;
    if (!canSave || savingNow.current || !open || !signal || signal.aborted) return;
    savingNow.current = true;
    setSaving(true);
    setNotice("");
    try {
      const next = await api.updateFeedPrompt(value, AbortSignal.any([signal, AbortSignal.timeout(10_000)]));
      if (signal.aborted) return;
      setPreference(next);
      field.current?.blur();
      saved();
      close();
    } catch (failure) {
      if (!signal.aborted) setNotice(errorMessage(failure));
    } finally {
      if (!signal.aborted) { savingNow.current = false; setSaving(false); }
    }
  }

  const capsule = "flex h-12 flex-1 items-center justify-center rounded-full bg-[#1f1f1f] text-[17px] text-white active:bg-[#1f1f1f]/60 disabled:text-white/28";
  return <section aria-label={`${term.feed}版块说明`} data-testid="feed-prompt-panel" inert={!open}
    className={cn("absolute inset-x-0 top-0 flex flex-col gap-2.5 px-2.5 pt-[var(--top-inset)] text-white",
      "motion-safe:transition-opacity motion-safe:duration-300", open ? "opacity-100" : "opacity-0")}>
    <div ref={card} style={{ height }} data-testid="feed-prompt-card"
      className="flex flex-col overflow-hidden rounded-[30px] bg-[#1f1f1f] motion-safe:transition-[height] motion-safe:duration-300 motion-safe:ease-out">
      <div className="flex flex-col gap-[17px] px-5 pt-[22px] pb-[26px]">
        <h2 className="text-[20px] leading-6 font-semibold">{term.feed}版块说明</h2>
        <p className="text-[15px] leading-5 text-white/60">助理按下面的说明挑选{term.feed}内容，修改后对新发布的内容生效。</p>
      </div>
      <div aria-hidden="true" className="h-px bg-white/8" />
      {preference ? <textarea ref={field} aria-label={`${term.feed}版块指示`} value={prompt} maxLength={4000} onChange={(event) => setPrompt(event.target.value)}
        onFocus={() => { tapHaptic(); setEditing(true); }} onBlur={() => setEditing(false)}
        className="min-h-0 flex-1 resize-none bg-transparent px-5 pt-3 text-[17px] leading-6 text-white outline-none" />
        : !notice ? <Loading className="flex-1 text-white/60 dark:text-white/60" />
        : <button type="button" className="mx-5 mt-3 self-start text-[17px] text-[#1493ff]" onClick={() => setAttempt((value) => value + 1)}>重试</button>}
      {notice && <p role="alert" className="px-5 pb-4 text-[13px] text-white/60">{notice}</p>}
    </div>
    <div className="flex gap-2.5">
      <button type="button" className={capsule} onClick={close} disabled={saving}>取消</button>
      <button type="button" className={capsule} onClick={() => void save()} disabled={!canSave}>{saving ? "正在保存" : "保存"}</button>
    </div>
  </section>;
}
