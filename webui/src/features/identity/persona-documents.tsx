import { Heart, MessageCircle } from "@/components/ui/icons";
import { lazy, Suspense, useCallback, useEffect, useRef, useState } from "react";
import { api } from "@/client/api";
import type { CSSProperties } from "react";
import type { Identity, PersonaDocument, PersonaDocumentID } from "@/client/api";
import { Button } from "@/components/ui/button";
import { Glyph } from "@/components/ui/glyph";
import { DesktopIcon } from "@/components/ui/desktop-icon";
import { cn } from "@/lib/utils";
import type { UpdateIdentity } from "./use-identity";

const Viewer = lazy(() => import("./persona-document").then(({ PersonaDocumentDialog }) => ({ default: PersonaDocumentDialog })));
const cards = [
  // `desktop` colours are those of the desktop 身份 tab (a deep red and a blue that lightens downwards).
  { id: "soul", name: "人设", icon: Heart, colors: ["#787d54", "#545739"], desktop: ["#8a2b36", "#7e252e", "#9b343c"] },
  { id: "memory", name: "记忆", icon: MessageCircle, colors: ["#058099", "#0a3d57"], desktop: ["#384ba1", "#5172a7", "#3e52a0"] },
] as const;

export function PersonaDocuments({ identity, updateIdentity, connectionPaused, desktop = false }: {
  identity: Identity; updateIdentity: UpdateIdentity; connectionPaused: boolean;
  /** The desktop 身份 tab: the name and 编辑 sit in a grey card, and the two covers are 140 pt tall. */
  desktop?: boolean;
}) {
  const [selection, setSelection] = useState<PersonaDocumentID>();
  const [modified, setModified] = useState<Partial<Record<PersonaDocumentID, string>>>({});
  const trigger = useRef<HTMLButtonElement>(null);

  function open(id: PersonaDocumentID, button: HTMLButtonElement) {
    trigger.current = button;
    setSelection(id);
  }

  const rememberDate = useCallback((document: PersonaDocument) => {
    const date = document.modifiedAt && new Date(document.modifiedAt);
    // The date reads 11.28.26.
    const formatted = date && Number.isFinite(date.valueOf())
      ? [date.getMonth() + 1, date.getDate(), date.getFullYear() % 100].map((part) => String(part).padStart(2, "0")).join(".")
      : undefined;
    setModified((current) => current[document.id] === formatted ? current : { ...current, [document.id]: formatted });
  }, []);

  // Each cover's date shows before it is opened, so the desktop reads both documents once.
  useEffect(() => {
    if (!desktop) return;
    const controller = new AbortController();
    for (const { id } of cards) void api.personaDocument(id, controller.signal).then(rememberDate).catch(() => undefined);
    return () => controller.abort();
  }, [desktop, rememberDate]);

  const viewer = selection && <Suspense fallback={null}>
    <Viewer key={selection} id={selection} desktop={desktop} updateIdentity={updateIdentity}
      trigger={trigger} close={() => setSelection(undefined)} onRead={rememberDate} connectionPaused={connectionPaused} />
  </Suspense>;

  if (desktop) return <div className="flex min-w-0 flex-col gap-5">
    {/* Desktop (1200 × 800): card #f3f4f5, 12 / 16 pt padding, the name 16 pt, then 编辑 as a 36 pt pill (#e7e8e9). */}
    <section aria-label="角色设定" className="flex min-w-0 flex-col gap-3 rounded-[20px] bg-[#f3f4f5] px-4 pt-3 pb-4 dark:bg-[#232325]">
      <h3 className="truncate text-[16px] leading-[22px] font-medium text-[#111112] dark:text-[#f4f4f4]">{identity.name}</h3>
      {(identity.tagline || identity.description) && <p className="-mt-2 line-clamp-3 whitespace-pre-wrap wrap-anywhere text-[13px] leading-[18px] text-[#686a6d] dark:text-[#adadad]">{identity.tagline || identity.description}</p>}
      <button type="button" aria-label="编辑角色设定" onClick={(event) => open("identity", event.currentTarget)}
        className="flex h-9 items-center justify-center gap-1.5 rounded-full bg-[#e7e8e9] text-[15px] leading-5 font-medium text-[#111112] outline-none hover:bg-[#dfe0e1] focus-visible:outline-2 focus-visible:outline-sky-700 dark:bg-[#323234] dark:text-[#f4f4f4] dark:hover:bg-[#3a3a3c]">
        <DesktopIcon name="pencil" size={14.5} />编辑
      </button>
    </section>
    <div className="grid grid-cols-2 gap-[15px]">
      {cards.map(({ id, name, icon: Icon, desktop: colors }) => (
        <button key={id} type="button" aria-label={`${name} 请谨慎访问${modified[id] ? ` ${modified[id]}` : ""}`}
          style={{ "--grain-a": colors[0], "--grain-b": colors[1], backgroundImage: `linear-gradient(160deg, ${colors[0]}, ${colors[1]} 55%, ${colors[2]})`, backgroundSize: "100% 100%", animation: "none" } as CSSProperties}
          className={cn("sprout-grain relative isolate flex h-[140px] min-w-0 flex-col items-start overflow-hidden rounded-[20px] ps-[17px] pe-4 pt-[18px] pb-4 text-start text-white",
            "outline-none focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-sky-700 dark:focus-visible:outline-sky-400")}
          onClick={(event) => open(id, event.currentTarget)}>
          <span className="text-[16px] leading-5 font-medium">{name}</span>
          <span className="mt-1 text-[10px] leading-3 text-white/65">请谨慎访问</span>
          <span className="mt-auto flex w-full items-end justify-between gap-1">
            <span className="text-[11px] leading-[14px] text-white/75 tabular-nums">{modified[id]}</span>
            <Icon aria-hidden="true" className="size-[17px] text-white/50" fill="currentColor" />
          </span>
        </button>
      ))}
    </div>
    {viewer}
  </div>;

  return <div className="flex min-w-0 flex-col gap-4">
    <h3 className="truncate text-[17px] leading-6 font-semibold">{identity.name}</h3>
    {identity.character && <p className="whitespace-pre-wrap wrap-anywhere text-sm text-stone-600 dark:text-stone-300">{identity.character}</p>}
    {identity.tagline && <p className="text-sm text-stone-600 dark:text-stone-300">{identity.tagline}</p>}
    {identity.description && <p className="whitespace-pre-wrap wrap-anywhere text-sm text-stone-600 dark:text-stone-300">{identity.description}</p>}
    <Button type="button" variant="secondary" className="h-9 rounded-full" aria-label="编辑角色设定"
      onClick={(event) => open("identity", event.currentTarget)}>
      <Glyph name="edit" size={18} data-icon="inline-start" />编辑
    </Button>
    <div className="grid grid-cols-2 gap-4">
      {cards.map(({ id, name, icon: Icon, colors }) => (
        <button key={id} type="button" aria-label={name}
          style={{ "--grain-a": colors[0], "--grain-b": colors[1] } as CSSProperties}
          className="sprout-grain relative isolate flex h-[149px] min-w-0 flex-col items-start overflow-hidden rounded-[22px] p-4 text-start text-white focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-sky-700 dark:focus-visible:outline-sky-400"
          onClick={(event) => open(id, event.currentTarget)}>
          <span className="text-[22px] leading-7 font-bold">{name}</span>
          <span className="text-xs text-white/65">请谨慎访问</span>
          <span className="mt-auto flex w-full items-end justify-between gap-1">
            <span className="text-xs text-white/75 tabular-nums">{modified[id]}</span>
            <Icon aria-hidden="true" className="size-6 text-white/50" fill="currentColor" />
          </span>
        </button>
      ))}
    </div>
    {viewer}
  </div>;
}
