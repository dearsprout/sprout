import type { ReactNode } from "react";
import { cn } from "@/lib/utils";

/**
 * Inline Markdown for short service text (feed posts, reasons), like iOS `MessageText.attributed` with
 * `.inlineOnlyPreservingWhitespace`: emphasis, strong, strike, code and links; line breaks stay as written.
 * As on iOS, `**` pairs match in order even next to Chinese punctuation, where CommonMark's flanking rule
 * would leave the stars visible. Only http(s) and mailto links become links; anything else stays text.
 */
export function InlineMarkdown({ text, className, linkClassName }: { text: string; className?: string; linkClassName?: string }) {
  return <span className={cn("whitespace-pre-wrap wrap-anywhere", className)}>{parse(text, linkClassName ?? defaultLink, "m")}</span>;
}

const defaultLink = "text-[#0264d4] underline-offset-2 hover:underline dark:text-[#1493ff]";

type Rule = { open: string; close: string; render: (children: ReactNode, key: string) => ReactNode };
const pairs: Rule[] = [
  { open: "**", close: "**", render: (children, key) => <strong key={key} className="font-semibold">{children}</strong> },
  { open: "__", close: "__", render: (children, key) => <strong key={key} className="font-semibold">{children}</strong> },
  { open: "~~", close: "~~", render: (children, key) => <s key={key}>{children}</s> },
  { open: "*", close: "*", render: (children, key) => <em key={key}>{children}</em> },
  { open: "_", close: "_", render: (children, key) => <em key={key}>{children}</em> },
];

export function safeLink(raw: string) {
  try {
    const url = new URL(raw.trim());
    return ["http:", "https:", "mailto:"].includes(url.protocol) ? url : undefined;
  } catch {
    return undefined;
  }
}

function link(label: ReactNode, raw: string, key: string, className: string) {
  const url = safeLink(raw);
  if (!url) return <span key={key}>{label}</span>;
  const web = url.protocol !== "mailto:";
  return <a key={key} href={url.href} className={className} {...(web ? { target: "_blank", rel: "noreferrer noopener" } : {})}>{label}</a>;
}

function parse(source: string, linkClass: string, prefix: string): ReactNode[] {
  const out: ReactNode[] = [];
  let text = "";
  let index = 0;
  const flush = () => { if (text) { out.push(text); text = ""; } };
  const key = () => `${prefix}.${out.length}`;
  while (index < source.length) {
    const rest = source.slice(index);
    const char = source[index];
    if (char === "\\" && index + 1 < source.length && /[\\`*_~[\]()<>!#]/.test(source[index + 1])) {
      text += source[index + 1];
      index += 2;
      continue;
    }
    if (char === "`") {
      const run = /^`+/.exec(rest)![0];
      const end = source.indexOf(run, index + run.length);
      if (end > index) {
        flush();
        out.push(<code key={key()} className="rounded bg-black/6 px-1 font-mono text-[0.92em] dark:bg-white/10">{source.slice(index + run.length, end)}</code>);
        index = end + run.length;
        continue;
      }
    }
    if (char === "<") {
      const auto = /^<((?:https?:\/\/|mailto:)[^\s<>]+)>/i.exec(rest);
      if (auto) {
        flush();
        out.push(link(auto[1], auto[1], key(), linkClass));
        index += auto[0].length;
        continue;
      }
    }
    if (char === "[") {
      const close = matchingBracket(source, index);
      const target = close > 0 ? /^\(\s*<?([^\s()<>]+)>?(?:\s+"[^"]*")?\s*\)/.exec(source.slice(close + 1)) : null;
      if (target) {
        flush();
        const label = parse(source.slice(index + 1, close), linkClass, key());
        out.push(link(label, target[1], key(), linkClass));
        index = close + 1 + target[0].length;
        continue;
      }
    }
    const rule = pairs.find((item) => rest.startsWith(item.open));
    if (rule) {
      const start = index + rule.open.length;
      const end = closing(source, start, rule);
      if (end > start) {
        flush();
        out.push(rule.render(parse(source.slice(start, end), linkClass, key()), key()));
        index = end + rule.close.length;
        continue;
      }
      // An unmatched delimiter is literal text.
      text += rule.open;
      index = start;
      continue;
    }
    text += char;
    index++;
  }
  flush();
  return out;
}

function matchingBracket(source: string, open: number) {
  let depth = 0;
  for (let index = open; index < source.length; index++) {
    if (source[index] === "\\") { index++; continue; }
    if (source[index] === "[") depth++;
    else if (source[index] === "]" && --depth === 0) return index;
  }
  return -1;
}

function closing(source: string, start: number, rule: Rule) {
  const single = rule.open.length === 1;
  // Emphasis cannot start with an app; underscores inside words (snake_case) stay literal.
  if (/\s/.test(source[start] ?? " ")) return -1;
  if (rule.open === "_" && start > 1 && /[\p{L}\p{N}]/u.test(source[start - 2])) return -1;
  for (let index = start; index < source.length; index++) {
    if (source[index] === "\\") { index++; continue; }
    if (source[index] === "`") {
      const end = source.indexOf("`", index + 1);
      if (end > 0) { index = end; continue; }
    }
    if (!source.startsWith(rule.close, index)) continue;
    // `*` must not be the first half of a `**` that closes an outer strong run.
    if (single && source[index + 1] === rule.close) { index++; continue; }
    if (index === start || /\s/.test(source[index - 1])) continue;
    if (rule.open === "_" && /[\p{L}\p{N}]/u.test(source[index + 1] ?? "")) continue;
    return index;
  }
  return -1;
}
