const maxBytes = 24_000;

/** A small UTF-8 file as text for the draft, under its name. Throws for anything else. */
export async function readTextFile(file: File) {
  if (file.size > maxBytes) throw new RangeError();
  const text = new TextDecoder("utf-8", { fatal: true }).decode(await file.arrayBuffer());
  return `${file.name}\n\n${text}`;
}
