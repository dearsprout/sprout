import { Check, ChevronRight, Paintbrush } from "@/components/ui/icons";
import { useEffect, useRef, useState } from "react";
import type { CSSProperties, ReactNode } from "react";
import { Failure } from "@/components/ui/feedback";
import { APIError, api } from "@/client/api";
import type { Identity } from "@/client/api";
import { errorMessage } from "@/client/format";
import { OptionRow } from "@/components/ui/option-row";
import { cn } from "@/lib/utils";
import { browserModes, portraitBackdrops, portraitPlacements, portraitSizeMetrics, portraitSizes, setBrowserTheme, setPortraitBackdrop, setPortraitPlacement, setPortraitSize,
  useBrowserDark, useBrowserTheme, usePortraitBackdrop, usePortraitPlacement, usePortraitSize } from "@/lib/browser-theme";
import { paintStyle, useSkinTheme } from "@/lib/skin-theme";
import { bubbleSurface, useBubbleColors } from "./bubble-colors";
import { AvatarPortrait, chatThemes, resolveChatBubbleColors, storedChatTheme, themeBubbleColor, validColor } from "./portrait";
import { chooseBubbleSource, refreshSkins, useSkins } from "./skins";
import type { UpdateIdentity } from "./use-identity";

const card = "settings-panel rounded-3xl bg-popover";
const row = "flex min-h-[54px] w-full items-center justify-between gap-3 px-[19px] text-lg";

export function SettingsAppearance({ identity, update, openSkins, ready = true, desktop = false }: { identity: Identity; update: UpdateIdentity; openSkins: () => void; ready?: boolean; desktop?: boolean }) {
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const request = useRef<object | null>(null);
  // An unmounted settings page must not publish a late response into another account's state.
  useEffect(() => () => { request.current = null; }, []);
  const appearance = useBrowserTheme();
  const dark = useBrowserDark();
  const backdrop = usePortraitBackdrop();
  const size = usePortraitSize();
  const metrics = portraitSizeMetrics(size);
  const placement = usePortraitPlacement();
  const skins = useSkins();
  const skin = useSkinTheme();
  const override = validColor(identity.avatar.chatThemeColorOverride)?.toLowerCase();
  const skinPaint = skin.bubble?.[dark ? "dark" : "light"];
  const stored = skins.directory?.selection.bubbleSource ?? (override ? "custom" : "avatar");
  // A skin without its own bubble leaves the colour to the avatar.
  const source = stored === "skin" && !skinPaint ? "avatar" : stored;
  // The theme in use: none while the bubbles follow the skin or have a colour outside the nine themes.
  const selected = source === "skin" ? undefined : source === "custom" && override ? storedChatTheme(override)?.id : "avatar";
  const colors = useBubbleColors(identity.avatar);
  const skinSwatch = skinPaint && paintStyle(skinPaint, skin.images, "18px");
  const customColor = resolveChatBubbleColors(override, undefined, dark).background;

  async function choose(value: string) {
    if (!ready || request.current) return;
    // The colour picked before stays stored, ready to be chosen again.
    if (!value && skins.directory) { await chooseBubbleSource("avatar"); return; }
    if (value === (override ?? "") && source !== "skin" && source !== "avatar") return;
    const token = {};
    request.current = token;
    setSaving(true);
    setError("");
    const body = new FormData();
    body.set("chatThemeColorOverride", value);
    try {
      const next = await api.updateAvatar(body);
      if (request.current === token) update(next, "avatar");
      void refreshSkins();
    } catch (failure) {
      if (request.current !== token) return;
      if (failure instanceof APIError && failure.status === 409) {
        try {
          const current = await api.identity();
          if (request.current === token) update(current);
        } catch { /* Keep the existing snapshot if the conflict refresh is unavailable. */ }
        if (request.current === token) setError("外观设置已变化，本次选择未保存。请核对后重新选择。");
      } else setError(errorMessage(failure));
    } finally {
      if (request.current === token) { request.current = null; setSaving(false); }
    }
  }

  return <div className="flex min-w-0 flex-col gap-4 pb-[22px]" data-testid="settings-appearance">
    {desktop ? (
      <div aria-hidden="true" data-testid="appearance-preview" className="pt-2 pb-1">
        <div className="relative mx-auto flex h-[228px] w-[368px] max-w-full overflow-hidden rounded-xl border-[2px] bg-background"
          style={{ borderColor: colors.background, boxShadow: `0 6px 24px color-mix(in srgb, ${colors.background} 24%, transparent)` }}>
          <div className="flex w-[44px] shrink-0 flex-col items-center border-e border-border bg-[#f7f7f8] pt-3 pb-3 dark:bg-[#1f1f21]">
            <div className="flex items-center gap-[4px]">
              <span className="size-[6px] rounded-full bg-[#ff5f57]" />
              <span className="size-[6px] rounded-full bg-[#febc2e]" />
              <span className="size-[6px] rounded-full bg-[#28c840]" />
            </div>
            <div className="mt-5 flex flex-col items-center gap-2.5">
              <span className="size-4 rounded-full bg-black/12 dark:bg-white/16" />
              <span className="size-3.5 rounded-full bg-black/7 dark:bg-white/10" />
              <span className="size-3.5 rounded-full bg-black/7 dark:bg-white/10" />
              <span className="size-3.5 rounded-full bg-black/7 dark:bg-white/10" />
            </div>
          </div>
          <div className="relative flex min-w-0 flex-1 flex-col justify-between px-4 pt-2.5 pb-3">
            <div className="flex flex-col gap-[7px]">
              <div className={cn("flex shrink-0 flex-col items-center justify-center", placement === "top" ? "h-[54px]" : "h-2")}>
                {placement === "top" && <><AvatarPortrait avatar={identity.avatar} backdrop={backdrop}
                  style={{ width: metrics.diameter * 0.42, height: metrics.diameter * 0.42 }} className="relative z-10" />
                <span className="max-w-full truncate rounded-full bg-white/85 px-1.5 py-[2px] text-[8px] leading-[10px] font-semibold dark:bg-[#323232]/85"
                  style={{ marginTop: -4 }}>{identity.name}</span></>}
              </div>
              <PreviewBubble width={148} height={24} trailing fill={bubbleSurface(colors, "10px")} />
              <PreviewBubble width={192} height={22} />
              <PreviewBubble width={126} height={20} trailing fill={bubbleSurface(colors, "10px")} />
              <PreviewBubble width={206} height={36} />
            </div>
            <div className="mx-auto h-5 w-[86%] rounded-full border border-border bg-card" />
            {placement === "corner" && <span className="absolute end-3 bottom-3 grid size-[32px] place-items-center rounded-full bg-white/90 shadow-[0_1px_6px_#11111226] dark:bg-[#323232]/90">
              <AvatarPortrait avatar={identity.avatar} backdrop={backdrop} className="size-[27px]" />
            </span>}
          </div>
        </div>
      </div>
    ) : (
      <div aria-hidden="true" data-testid="appearance-preview" className="h-[299px] overflow-hidden pt-[26px]">
        <div className="relative mx-auto flex w-[196px] max-w-full flex-col gap-[7px] rounded-t-4xl border-[3px] bg-[#fcfcfc] p-[10px] dark:bg-[#050505]"
          style={{ borderColor: colors.background, boxShadow: `0 0 22px color-mix(in srgb, ${colors.background} 35%, transparent)` }}>
          <div className={cn("flex shrink-0 flex-col items-center justify-center", placement === "top" ? "h-16" : "h-[22px]")}>
            {placement === "top" && <><AvatarPortrait avatar={identity.avatar} backdrop={backdrop}
              style={{ width: metrics.diameter * 0.45, height: metrics.diameter * 0.45 }} className="relative z-10" />
            <span className="max-w-full truncate rounded-full bg-white/80 px-1.5 py-[3px] text-[8px] leading-[10px] font-semibold dark:bg-[#323232]/80"
              style={{ marginTop: -4.5 }}>{identity.name}</span></>}
          </div>
          <PreviewBubble width={116} height={34} trailing fill={bubbleSurface(colors, "10px")} />
          <PreviewBubble width={150} height={21} />
          <PreviewBubble width={102} height={20} trailing fill={bubbleSurface(colors, "10px")} />
          <PreviewBubble width={166} height={75} />
          {placement === "corner" && <span className="absolute end-[10px] bottom-[10px] grid size-[34px] place-items-center rounded-full bg-white/85 shadow-[0_1px_6px_#11111226] dark:bg-[#323232]/85">
            <AvatarPortrait avatar={identity.avatar} backdrop={backdrop} className="size-[29px]" />
          </span>}
        </div>
      </div>
    )}
    <button type="button" data-settings-row="skins" onClick={openSkins}
      className={cn(card, row, "text-start hover:bg-stone-50 focus-visible:outline-2 focus-visible:outline-sky-600 dark:hover:bg-[#3a3a3a]")}>
      <span className="flex-1">皮肤</span>
      <span className="truncate text-muted-foreground">{skins.directory?.skins?.find(({ id }) => id === skins.directory?.selection.skinId)?.name}</span>
      <ChevronRight aria-hidden="true" className="-ms-1.5 size-4 shrink-0 text-muted-foreground" strokeWidth={1.65} />
    </button>
    <fieldset disabled={saving || skins.saving || !ready} aria-busy={saving || skins.saving} className="min-w-0">
      <legend className="mb-2 pl-3 text-sm font-semibold text-muted-foreground">聊天主题</legend>
      <div className={cn(card, "flex h-[70px] items-center gap-3 overflow-x-auto overscroll-x-contain px-[14px] [scrollbar-width:none]")}>
        {skinSwatch && <ThemeChoice name="跟随皮肤" selected={source === "skin"} color={skinSwatch.backgroundColor} onChoose={() => void chooseBubbleSource("skin")}>
          <span className="grid size-9 place-items-center rounded-full" style={skinSwatch}><Paintbrush aria-hidden="true" size={16} strokeWidth={1.8} /></span>
        </ThemeChoice>}
        {chatThemes.map((theme) => <ThemeChoice key={theme.id} name={theme.title} selected={selected === theme.id}
          color={themeBubbleColor(theme, dark)} onChoose={() => void choose(theme.storedHex ?? "")}>
          {theme.id === "avatar" ? <AvatarPortrait avatar={identity.avatar} still className="size-9" />
            : <span className="size-9 rounded-full" style={{ backgroundColor: themeBubbleColor(theme, dark) }} />}
        </ThemeChoice>)}
        {source === "custom" && override && !selected && <span role="img" aria-label="自定义主题，已选中" className="grid size-11 shrink-0 place-items-center rounded-full border-2"
          style={{ borderColor: customColor }}><span className="size-9 rounded-full border-[3px] border-[#fcfcfc] dark:border-[#050505]" style={{ backgroundColor: customColor }} /></span>}
      </div>
    </fieldset>
    {(error || skins.failure) && <Failure message={error || skins.failure!} />}
    <Group title="助理形象">
      <OptionMenu label="位置" value={placement} options={portraitPlacements} choose={setPortraitPlacement} />
      {placement === "top" && <><Divider />
      <OptionMenu label="大小" value={size} options={portraitSizes} choose={setPortraitSize} /></>}
      <Divider />
      <OptionMenu label="背景颜色" value={backdrop} options={portraitBackdrops} choose={setPortraitBackdrop} />
    </Group>
    <Group title="模式">
      <div role="radiogroup" aria-label="模式">
        {browserModes.map((mode, index) => <div key={mode.id}>
          {index > 0 && <Divider />}
          <label className={cn(row, "relative cursor-pointer")}>
            <input type="radio" name="sprout-browser-theme" value={mode.id} checked={appearance === mode.id}
              onChange={() => setBrowserTheme(mode.id)} className="peer sr-only" />
            <span>{mode.title}</span>
            {appearance === mode.id && <Check aria-hidden="true" size={20} className="text-link" />}
            <span aria-hidden="true" className="pointer-events-none absolute inset-1 rounded-xl peer-focus-visible:outline-2 peer-focus-visible:outline-sky-600" />
          </label>
        </div>)}
      </div>
    </Group>
  </div>;
}

function PreviewBubble({ width, height, trailing, fill }: { width: number; height: number; trailing?: boolean; fill?: CSSProperties }) {
  return <div className={cn("shrink-0 rounded-lg", trailing ? "self-end" : "self-start bg-[#eaeaec] dark:bg-[#1f1f1f]")}
    style={{ width, height, maxWidth: "100%", ...fill }} />;
}

function Group({ title, children }: { title: string; children: ReactNode }) {
  return <fieldset className="min-w-0"><legend className="mb-2 pl-3 text-sm font-semibold text-muted-foreground">{title}</legend>
    <div className={card}>{children}</div></fieldset>;
}

function Divider() { return <div aria-hidden="true" className="ml-4 h-px bg-border" />; }

function OptionMenu<T extends string>({ label, value, options, choose }: {
  label: string; value: T; options: readonly { id: T; title: string }[]; choose: (value: T) => void;
}) {
  return <OptionRow label={label} value={value} text={options.find((option) => option.id === value)?.title}
    choose={(next) => choose(next as T)} className="px-[19px]">
    {options.map((option) => <option key={option.id} value={option.id}>{option.title}</option>)}
  </OptionRow>;
}

function ThemeChoice({ name, selected, color, onChoose, children }: {
  name: string; selected: boolean; color: string; onChoose: () => void; children: ReactNode;
}) {
  return <label className="relative grid size-11 shrink-0 cursor-pointer place-items-center rounded-full">
    <input type="radio" name="sprout-settings-chat-theme" aria-label={name} checked={selected} onChange={onChoose} className="peer sr-only" />
    <span className="grid size-11 place-items-center rounded-full border-2 border-transparent peer-checked:border-[var(--swatch)] peer-focus-visible:outline-2 peer-focus-visible:outline-offset-2 peer-focus-visible:outline-sky-600"
      style={{ "--swatch": color } as CSSProperties}>{children}</span>
  </label>;
}
