import { useEffect, useRef, useState } from "react";
import type { RefObject } from "react";
import { postNative } from "@/lib/native-shell";

/**
 * Files for the Mac client's quick chat: from 「+」, dropped on the panel, or dropped on the floating button. For the last
 * the shell sends `files`, and answers the file picker this opens with what was dropped instead of showing a dialog.
 */
export function QuickFiles({ picker, add }: { picker: RefObject<HTMLInputElement | null>; add: (files: File[]) => void }) {
  const latest = useRef(add);
  latest.current = add;
  const [over, setOver] = useState(false);

  useEffect(() => {
    const dropped = (event: Event) => {
      if ((event as CustomEvent<{ type?: string }>).detail?.type === "files") picker.current?.click();
    };
    window.addEventListener("sprout-native", dropped);
    postNative({ type: "filesReady" });
    return () => window.removeEventListener("sprout-native", dropped);
  }, [picker]);

  useEffect(() => {
    let depth = 0;
    // A picture dragged out of the chat itself also counts as a file.
    let own = false;
    const carriesFiles = (event: DragEvent) => !own && Boolean(event.dataTransfer?.types.includes("Files"));
    const listeners = {
      dragstart: () => { own = true; },
      dragend: () => { own = false; },
      dragenter: (event: DragEvent) => { if (carriesFiles(event)) { event.preventDefault(); depth++; setOver(true); } },
      dragleave: (event: DragEvent) => { if (carriesFiles(event) && --depth <= 0) { depth = 0; setOver(false); } },
      dragover: (event: DragEvent) => {
        if (!carriesFiles(event) || !event.dataTransfer) return;
        event.preventDefault();
        event.dataTransfer.dropEffect = "copy";
      },
      drop: (event: DragEvent) => {
        if (!carriesFiles(event)) return;
        event.preventDefault();
        depth = 0;
        setOver(false);
        latest.current([...event.dataTransfer?.files ?? []]);
      },
    };
    const entries = Object.entries(listeners) as [string, EventListener][];
    for (const [type, listener] of entries) document.addEventListener(type, listener);
    return () => { for (const [type, listener] of entries) document.removeEventListener(type, listener); };
  }, []);

  return <>
    <input ref={picker} type="file" multiple hidden onChange={(event) => {
      const files = [...event.currentTarget.files ?? []];
      event.currentTarget.value = "";
      add(files);
    }} />
    {over && <div data-testid="quick-drop" className="pointer-events-none absolute inset-0 z-20 grid place-items-center rounded-[22px] border-2 border-dashed border-black/25 bg-white text-[15px] font-medium text-[#111112] dark:border-white/30 dark:bg-[#232325] dark:text-[#f4f4f4]">
      松手添加文件
    </div>}
  </>;
}
