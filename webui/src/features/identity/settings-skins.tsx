import { ChevronLeft, ChevronRight } from "@/components/ui/icons";
import { useContext, useEffect, useLayoutEffect, useRef, useState } from "react";
import type { CSSProperties, ReactNode } from "react";
import type { Skin } from "@/client/api";
import { Failure, Loading } from "@/components/ui/feedback";
import { Glyph, GlyphPreview } from "@/components/ui/glyph";
import type { GlyphName } from "@/components/ui/glyph";
import { useBrowserDark, usePortraitPlacement } from "@/lib/browser-theme";
import { paintStyle } from "@/lib/skin-theme";
import { cn } from "@/lib/utils";
import { AssistantLook, AssistantPortrait, resolveChatBubbleColors } from "./portrait";
import { chooseSkin, refreshSkins, useSkins } from "./skins";

const quiet = "text-[#676c6c] dark:text-[#adadad]";

/**
 * 设置 → 外观 → 皮肤 (iOS `SkinSettings`): the skins side by side, each a small picture of the app drawn from the skin's
 * own files. It opens at the skin in use. Scrolling only looks; the button changes the skin, which every device follows.
 */
export function SettingsSkins({ name, ready = true, desktop = false }: { name: string; ready?: boolean; desktop?: boolean }) {
  const { directory, pendingID, saving, failure } = useSkins();
  const [shownID, setShownID] = useState<string>();
  const track = useRef<HTMLDivElement>(null);
  const selectedID = directory?.selection.skinId;
  const skins = directory?.skins ?? [];
  const shown = skins.find(({ id }) => id === shownID) ?? skins.find(({ id }) => id === selectedID);
  useEffect(() => { if (ready) void refreshSkins(); }, [ready]);

  const opened = useRef(false);
  function show(id: string | undefined, behavior: ScrollBehavior = "smooth") {
    const row = track.current;
    const card = row?.querySelector<HTMLElement>(`[data-skin="${CSS.escape(id ?? "")}"]`);
    if (!row || !card) return;
    const still = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
    row.scrollTo({ left: card.offsetLeft - (row.clientWidth - card.offsetWidth) / 2, behavior: still ? "auto" : behavior });
  }
  // At the skin in use from the first frame, and again when it changes here or on another device.
  useLayoutEffect(() => {
    if (!selectedID) return;
    show(selectedID, opened.current ? "smooth" : "auto");
    opened.current = true;
    setShownID(selectedID);
  }, [selectedID]);

  if (!directory) return ready ? <Loading page label="正在读取皮肤" /> : <p className={cn("py-16 text-center text-[15px]", quiet)}>连接服务后可以更换皮肤。</p>;
  const index = skins.findIndex(({ id }) => id === shown?.id);
  const inUse = shown?.id === selectedID;
  const pending = pendingID !== undefined;

  /** The card nearest the middle is the one described below. */
  function follow() {
    const row = track.current;
    if (!row) return;
    const middle = row.scrollLeft + row.clientWidth / 2;
    const distance = (card: HTMLElement) => Math.abs(card.offsetLeft + card.offsetWidth / 2 - middle);
    const nearest = [...row.querySelectorAll<HTMLElement>("[data-skin]")].reduce<HTMLElement | undefined>((best, card) => !best || distance(card) < distance(best) ? card : best, undefined);
    setShownID(nearest?.dataset.skin);
  }

  return <section aria-label="皮肤" aria-busy={saving} className="flex min-w-0 flex-col items-center" data-testid="settings-skins"
    style={{ "--skin-width": desktop ? "170px" : "min(62vw, calc((100dvh - 330px) * 0.4875), 290px)" } as CSSProperties}>
    <div className={cn("relative self-stretch", desktop ? "-mx-6" : "-mx-5")}>
      <div ref={track} onScroll={follow} data-testid="skin-carousel"
        className="relative flex snap-x snap-mandatory gap-[18px] overflow-x-auto overscroll-x-contain px-[calc(50%-var(--skin-width)/2)] py-4 [scrollbar-width:none]">
        {skins.map((skin) => <button key={skin.id} type="button" data-skin={skin.id} aria-label={skin.name} aria-current={skin.id === shown?.id || undefined} onClick={() => show(skin.id)}
          className={cn("shrink-0 snap-center snap-always rounded-[calc(var(--skin-width)*0.133)] text-start focus-visible:outline-2 focus-visible:outline-offset-4 focus-visible:outline-sky-600 motion-safe:transition-[scale,opacity] motion-safe:duration-200",
            skin.id !== shown?.id && "scale-[0.92] opacity-70")}>
          <SkinScreen skin={skin} name={name} />
        </button>)}
      </div>
      {desktop && <>
        <Step label="上一套" disabled={index <= 0} go={() => show(skins[index - 1]?.id)} className="start-4"><ChevronLeft aria-hidden="true" size={18} /></Step>
        <Step label="下一套" disabled={index >= skins.length - 1} go={() => show(skins[index + 1]?.id)} className="end-4"><ChevronRight aria-hidden="true" size={18} /></Step>
      </>}
    </div>
    <div aria-live="polite" className={cn("text-center", desktop ? "mt-0.5" : "mt-1.5")}>
      <p className="text-[20px] leading-[25px] font-semibold">{shown?.name}</p>
      <p className={cn("mt-1 min-h-[18px] text-[13px] leading-[18px]", quiet)}>{shown?.description}</p>
      {shown?.terms && <p className={cn("text-[13px] leading-[18px]", quiet)}>功能名称：{termNames.flatMap((key) => shown.terms?.[key] ?? []).join("、")}</p>}
    </div>
    <button type="button" data-testid="skin-use" disabled={!shown || inUse || saving || !ready} onClick={() => { if (shown) void chooseSkin(shown.id); }}
      className={cn("mt-3 grid w-[200px] place-items-center rounded-full text-[17px] font-semibold focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-sky-600", desktop ? "h-10" : "h-12",
        inUse ? cn("bg-black/6 dark:bg-white/10", quiet) : "bg-[#101010] text-white active:opacity-70 dark:bg-[#f4f4f4] dark:text-[#101010]")}>
      {pending ? <Loading inline label="正在更换" /> : inUse ? "使用中" : "使用"}
    </button>
    {failure && <div className="mt-2.5"><Failure message={failure} /></div>}
  </section>;
}

function Step({ label, disabled, go, className, children }: { label: string; disabled: boolean; go: () => void; className: string; children: ReactNode }) {
  return <button type="button" aria-label={label} title={label} disabled={disabled} onClick={go}
    className={cn("absolute top-1/2 grid size-9 -translate-y-1/2 place-items-center rounded-full bg-white text-[#111112] shadow-[0_1px_4px_#0000001f,0_0_0_0.5px_#0000000f] hover:bg-[#f6f6f6] disabled:opacity-0 dark:bg-[#3a3a3c] dark:text-[#f2f2f4]", className)}>{children}</button>;
}

const termNames = ["app", "idea", "goal", "tracking", "library", "feed"];

const tabs: GlyphName[] = ["tab.chat", "tab.feed", "tab.ideas", "tab.goals", "tab.library"];

/** What a skin draws, whether or not it is in use. */
function useSkinParts(skin: Skin) {
  const dark = useBrowserDark();
  const { avatar } = useContext(AssistantLook);
  const paint = skin.bubble?.[dark ? "dark" : "light"];
  // A skin without its own bubble keeps the avatar's colour.
  const plain = resolveChatBubbleColors(undefined, avatar?.chatThemeColor, dark);
  return {
    icon: (name: GlyphName, size = 24) => <GlyphPreview key={name} name={name} src={skin.icons?.[name]?.svg} size={size} />,
    bubble: (radius: string): CSSProperties => paint ? paintStyle(paint, {}, radius) : { backgroundColor: plain.background, color: plain.foreground },
  };
}

const edge = "border border-black/8 bg-white dark:border-white/12 dark:bg-[#262626]";

/** The whole app in a skin, laid out at a phone's size (390 × 800) and scaled to `--skin-width`. */
function SkinScreen({ skin, name }: { skin: Skin; name: string }) {
  const { icon, bubble } = useSkinParts(skin);
  const placement = usePortraitPlacement();
  const showAvatar = placement === "top";
  const said = (text: string, own: boolean) => <span className={cn("max-w-[290px] rounded-[20px] px-4 py-2.5 text-[17px] leading-[22px]", own ? "self-end" : "self-start bg-[#eaeaec] dark:bg-[#2b2b2d]")}
    style={own ? bubble("20px") : undefined}>{text}</span>;
  return <span aria-hidden="true" className="block h-[calc(var(--skin-width)*2.0513)] w-[var(--skin-width)] overflow-hidden rounded-[calc(var(--skin-width)*0.133)] shadow-[0_5px_18px_#0000001a,0_0_0_1px_#00000014] dark:shadow-[0_0_0_1px_#ffffff24]">
    <span className="flex h-[800px] w-[390px] origin-top-left flex-col gap-3 bg-[#fcfcfc] px-4 pt-6 pb-[22px] text-[#101010] dark:bg-[#171717] dark:text-[#f4f4f4]"
      style={{ scale: "calc(var(--skin-width) / 390px)" }}>
      <span className={cn("relative mb-3.5 flex shrink-0 items-start justify-between", showAvatar ? "h-[98px]" : "h-[46px]")}>
        <span className={cn(edge, "grid size-[46px] place-items-center rounded-full")}>{icon("menu", 26)}</span>
        {showAvatar && <span className="absolute start-1/2 top-0 flex -translate-x-1/2 flex-col items-center">
          <span className="relative z-10 block size-[68px] overflow-hidden rounded-full"><AssistantPortrait still className="size-full" /></span>
          <span className="-mt-[5px] max-w-[170px] truncate rounded-full bg-[#fefefe] px-3.5 py-[7px] text-[14px] leading-[21px] font-semibold shadow-[0_1px_5px_#00000014] dark:bg-[#282828]">{name}</span>
        </span>}
        <span className={cn(edge, "flex h-[46px] items-center rounded-full")}>
          <span className="grid w-[44px] place-items-center"><Glyph name="phone" /></span>
          {placement === "hidden" && <><span className="h-5 w-px bg-black/10 dark:bg-white/14" /><span className="grid w-[44px] place-items-center"><Glyph name="assistant" /></span></>}
        </span>
      </span>
      {said("早上好，今天有两件事。", false)}
      {said("今天有什么安排？", true)}
      {said("上午十点开会，下午五点前交周报。需要我提前提醒你吗？", false)}
      {said("好，提前十分钟叫我", true)}
      <span className={cn(edge, "mt-auto flex h-[50px] shrink-0 items-center gap-3 rounded-full px-4 text-[17px]")}>
        {icon("composer.plus")}<span className="flex-1 text-[#a0a3a4]">发消息</span>{icon("mic")}
      </span>
      <span className="flex shrink-0 gap-2"><span className={cn(edge, "flex h-[62px] flex-1 items-stretch rounded-full p-[5px]")}>
        {tabs.slice(0, placement === "corner" ? 4 : 5).map((tab, index) => <span key={tab} className={cn("grid flex-1 place-items-center rounded-full", index === 0 && "bg-[#ececec] dark:bg-[#3b3b3b]")}>{icon(tab, 26)}</span>)}
      </span>
      {placement === "corner" && <span className={cn(edge, "grid size-[62px] place-items-center rounded-full")}><span className="block size-[52px] overflow-hidden rounded-full"><AssistantPortrait still className="size-full" /></span></span>}</span>
    </span>
  </span>;
}

/** A corner of the app in a skin, for the card in the chat: the menu, the assistant, one bubble and the tab icons. */
export function SkinPreview({ skin }: { skin: Skin }) {
  const { icon, bubble } = useSkinParts(skin);
  return <span aria-hidden="true" className="flex w-full flex-col gap-3 rounded-[14px] bg-[#fcfcfc] p-3.5 text-[#101010] dark:bg-[#171717] dark:text-[#f4f4f4]">
    <span className="grid h-[34px] grid-cols-[1fr_auto_1fr] items-center">
      {icon("menu")}
      <span className="block size-[34px] overflow-hidden rounded-full"><AssistantPortrait still className="size-full" /></span>
    </span>
    <span className="self-end rounded-[17px] px-[13px] py-2 text-[15px] leading-5" style={bubble("17px")}>今天有什么安排？</span>
    <span className="flex justify-around">{tabs.map((tab) => icon(tab))}</span>
  </span>;
}
