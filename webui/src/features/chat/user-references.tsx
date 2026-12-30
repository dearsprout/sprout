import { AlarmClock, FileText, Folder, Globe, Lightbulb, Link2, Mail, Newspaper, SquareCheck } from "@/components/ui/icons";
import { useEffect, useId } from "react";
import type { MouseEvent } from "react";
import { api, observeAppPreview } from "@/client/api";
import type { CardOf, MessageCard, MessageQuote } from "@/client/api";
import { CatalogIcon } from "@/components/ui/catalog-icon";
import { Glyph } from "@/components/ui/glyph";
import { KeptPicture } from "@/components/ui/kept-picture";
import { rememberAppIcons, refreshAppIcon, AppIcon } from "@/features/apps/app-icon";
import { cn } from "@/lib/utils";
import { term } from "@/lib/skin-theme";
import { cardSummary } from "./widget";

type OpenReference<Reference = MessageCard> = (reference: Reference) => void;
type OpenApp = (id: string) => void;

export function userBubbleWidth(mobile: boolean) {
  return mobile ? "max-w-[calc(100%-60px)]" : "max-w-[min(82%,520px)]";
}

export function referenceAction(reference: MessageCard, onOpen?: OpenReference, onOpenApp?: OpenApp) {
  if (reference.kind === "app" && onOpenApp) return { icon: Folder, label: `打开${term.app}`, click: () => onOpenApp(reference.id) };
  if (!onOpen) return;
  if (reference.kind === "task") return { icon: AlarmClock, label: "查看任务", click: () => onOpen(reference) };
  if (reference.kind === "goal" && reference.sessionId) return { icon: SquareCheck, label: `打开${term.goal}`, click: () => onOpen(reference) };
  if (reference.kind === "idea") return { icon: Lightbulb, label: `打开${term.idea}`, click: () => onOpen(reference) };
  if (reference.kind === "feed_post") return { icon: Newspaper, label: `打开${term.feed}`, click: () => onOpen(reference) };
  if (reference.kind === "mail_thread") return { icon: Mail, label: "查看邮件往来", click: () => onOpen(reference) };
  if (reference.kind === "browser_run") return { icon: Globe, label: "查看浏览器任务", click: () => onOpen(reference) };
}

export function useAppReferenceIcon(reference: CardOf<"app">, sessionID?: string) {
  const { id, icon } = reference;
  useEffect(() => { rememberAppIcons([{ id, icon }]); }, [id, icon]);
  useEffect(() => sessionID ? observeAppPreview(sessionID, id, () => void refreshAppIcon(id)) : undefined, [sessionID, id]);
}

function AppQuoteIcon({ reference, sessionID }: { reference: CardOf<"app">; sessionID?: string }) {
  useAppReferenceIcon(reference, sessionID);
  return <AppIcon appID={reference.id} className="size-9" fallback={<Folder size={21} />} />;
}

export function QuoteIcon({ reference, sessionID }: { reference: MessageCard; sessionID?: string }) {
  if (reference.kind === "idea" || reference.kind === "feed_post") {
    return <CatalogIcon kind={reference.kind === "idea" ? "idea" : "feed"} name={reference.iconName ?? ""} compact />;
  }
  const Icon = reference.kind === "goal" ? SquareCheck : reference.kind === "task" ? AlarmClock
    : reference.kind === "link" || reference.kind === "connector_connect" ? Link2 : reference.kind === "browser_run" ? Globe : reference.kind === "mail_thread" ? Mail : FileText;
  return <span aria-hidden="true" className="grid size-9 shrink-0 place-items-center">
    {reference.kind === "app" ? <AppQuoteIcon reference={reference} sessionID={sessionID} /> : <Icon size={21} />}
  </span>;
}

const surface = "min-w-0 rounded-[20px] bg-[#f3f3f4] text-start wrap-anywhere dark:bg-[#232325]";
const focus = "focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-sky-700 dark:focus-visible:outline-sky-400";

type QuoteProps = {
  assistant: string;
  mobile: boolean;
  sessionID?: string;
  onOpen?: OpenReference<MessageQuote>;
  onOpenApp?: OpenApp;
  keepComposerFocus: (event: MouseEvent) => void;
};

function UserQuote({ reference, last, assistant, mobile, sessionID, onOpen, onOpenApp, keepComposerFocus }:
  QuoteProps & { reference: MessageQuote; last: boolean }) {
  const description = useId();
  if (reference.kind === "message") {
    const name = reference.title === "你的消息" ? "你自己" : assistant || "Sprout";
    // An answer to one picture or video shows it, faded, within 180 x 180 px; the bubble covers its lower edge.
    const picture = reference.artifactId && sessionID;
    const body = reference.stickerId
      ? <KeptPicture src={api.stickerURL(reference.stickerId)} className={cn("min-h-[32px] opacity-60 [&>canvas]:size-auto! [&>canvas]:max-h-[72px] [&>canvas]:max-w-[72px] [&>canvas]:rounded-[9px]", last && "mb-4")} />
      : picture
      ? <KeptPicture src={api.quotedPictureURL(sessionID, reference.artifactId!, reference.times?.[0])} className="min-h-[60px] min-w-[60px] opacity-60 [&>canvas]:size-auto! [&>canvas]:max-h-[180px] [&>canvas]:max-w-[180px]" />
      : <span id={description} className="line-clamp-2">{reference.summary}</span>;
    const style = reference.stickerId ? "block shrink-0" : picture ? "block shrink-0 overflow-hidden rounded-[20px]" : cn(surface, "w-fit max-w-full px-4 pt-2.5", last ? "pb-[22px]" : "pb-2.5");
    return <li className={cn("flex w-full min-w-0 flex-col items-end gap-1.5", userBubbleWidth(mobile))}>
      <span className="me-4 flex max-w-[calc(100%-16px)] items-center gap-[5px]">
        <Glyph name="reply" size={14} /><span className="truncate">你回复了{name}</span>
      </span>
      {onOpen ? <button type="button" aria-label={`查看原消息：${reference.title}`} aria-describedby={picture || reference.stickerId ? undefined : description}
        className={cn(style, focus)} onClick={() => onOpen(reference)}>{body}</button> : <span className={style}>{body}</span>}
    </li>;
  }

  const action = referenceAction(reference, onOpen, onOpenApp);
  const summary = cardSummary(reference);
  const unavailable = reference.kind === "goal" && !reference.sessionId;
  const style = cn(surface, "flex w-full items-center gap-[13px] px-3.5 pt-3", last ? "pb-6" : "pb-3");
  const body = <>
    <QuoteIcon reference={reference} sessionID={sessionID} />
    <span className="flex min-w-0 flex-1 flex-col gap-0.5">
      <span className="line-clamp-2 text-[15px] leading-5 font-semibold text-[#505357] dark:text-[#c9c9cc]">{reference.title}</span>
      {(unavailable || summary) && <span id={description} className="line-clamp-2">
        {unavailable && "原目标不可查看。"}{summary}
      </span>}
    </span>
  </>;
  return <li data-slot={reference.kind === "goal" ? "goal-history-reference" : undefined} className="w-full min-w-0 max-w-[240px]">
    {action ? <button type="button" className={cn(style, focus)} aria-label={`${action.label} ${reference.title}`}
      aria-describedby={summary ? description : undefined} onClick={action.click}
      data-keep-composer-focused={reference.kind === "goal" || undefined}
      onMouseDown={reference.kind === "goal" ? keepComposerFocus : undefined}>{body}</button> : <div className={style}>{body}</div>}
  </li>;
}

/** `apart`: what follows has no bubble to cover the edge of the quote. */
export function UserReferences({ references, apart = false, ...props }: QuoteProps & { references: MessageQuote[]; apart?: boolean }) {
  // Only the final quote extends 12px under the following bubble. Its extra
  // bottom padding keeps both the text and icon above the overlap.
  return <ul aria-label="消息引用" className={cn("flex w-full min-w-0 flex-col items-end gap-2 text-[13px] leading-[18px] text-[#65696d] dark:text-[#b7b9bc]", apart ? "mb-1.5" : "-mb-3")}>
    {references.map((reference, index) => <UserQuote key={JSON.stringify([reference.kind, "sessionId" in reference && reference.sessionId, reference.id])}
      reference={reference} last={!apart && index === references.length - 1} {...props} />)}
  </ul>;
}
