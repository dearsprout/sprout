/** The desktop document toolbar's formats, applied to Markdown source. */
export type MarkdownFormat = "bold" | "italic" | "h1" | "h2" | "h3" | "bullet" | "number";

export type FormattedMarkdown = { text: string; start: number; end: number };

const heading = /^#{1,6}\s+/;
const bullet = /^(\s*)[-*+]\s+/;
const numbered = /^(\s*)\d+[.)]\s+/;

/**
 * Applies one toolbar format to `text` at the selection [start, end) and returns the new text and selection.
 * Inline formats wrap (or unwrap) the selection; block formats toggle a prefix on every selected line.
 */
export function formatMarkdown(text: string, start: number, end: number, format: MarkdownFormat): FormattedMarkdown {
  if (format === "bold" || format === "italic") {
    const mark = format === "bold" ? "**" : "*";
    const selected = text.slice(start, end);
    if (selected.length >= mark.length * 2 && selected.startsWith(mark) && selected.endsWith(mark)) {
      const inner = selected.slice(mark.length, -mark.length);
      return { text: text.slice(0, start) + inner + text.slice(end), start, end: start + inner.length };
    }
    if (text.slice(start - mark.length, start) === mark && text.slice(end, end + mark.length) === mark) {
      return {
        text: text.slice(0, start - mark.length) + selected + text.slice(end + mark.length),
        start: start - mark.length, end: end - mark.length,
      };
    }
    return { text: text.slice(0, start) + mark + selected + mark + text.slice(end), start: start + mark.length, end: end + mark.length };
  }

  const lineStart = text.lastIndexOf("\n", start - 1) + 1;
  // A selection that ends right after a line break does not take in the next line.
  const last = end > start && text[end - 1] === "\n" ? end - 1 : end;
  const found = text.indexOf("\n", Math.max(last, lineStart));
  const lineEnd = found < 0 ? text.length : found;
  const lines = text.slice(lineStart, lineEnd).split("\n");

  let next: string[];
  if (format === "bullet") {
    const all = lines.every((line) => bullet.test(line));
    next = lines.map((line) => all ? line.replace(bullet, "$1") : `- ${line.replace(numbered, "$1").replace(bullet, "$1")}`);
  } else if (format === "number") {
    const all = lines.every((line) => numbered.test(line));
    next = lines.map((line, index) => all ? line.replace(numbered, "$1") : `${index + 1}. ${line.replace(bullet, "$1").replace(numbered, "$1")}`);
  } else {
    const prefix = `${"#".repeat(Number(format.slice(1)))} `;
    const all = lines.every((line) => line.startsWith(prefix) && !line.startsWith(`${prefix.trim()}#`));
    next = lines.map((line) => all ? line.replace(heading, "") : prefix + line.replace(heading, ""));
  }

  const block = next.join("\n");
  const caret = lineStart + block.length;
  return {
    text: text.slice(0, lineStart) + block + text.slice(lineEnd),
    start: start === end ? caret : lineStart,
    end: caret,
  };
}
