import { useCallback, useLayoutEffect, useRef, useState } from "react";
import type { CompositionEvent, FormEvent, KeyboardEvent, RefObject } from "react";
import type { BrowserStreamInput, BrowserStreamKey } from "@/client/api";
import type { StreamEditable, StreamFocus, StreamPicture } from "./browser-stream";
import type { StreamReceipt } from "./use-browser-stream";

type KeyboardInput = Extract<BrowserStreamInput, { kind: "insert_text" | "key" | "clipboard_paste" }>;
const keys = new Set<string>([
  "Backspace", "Delete", "Enter", "Tab", "Escape", "ArrowLeft", "ArrowRight", "ArrowUp", "ArrowDown", "Home", "End", "PageUp", "PageDown",
]);
const caretAnchor = "\u200B";

function clearHostInput(element: HTMLTextAreaElement) {
  element.value = caretAnchor;
  element.setSelectionRange(caretAnchor.length, caretAnchor.length);
}

export function useRemoteKeyboard({ active, connectionID, revision, picture, canType, canKey, canPaste, send, onLimit }: {
  active: boolean;
  connectionID?: number;
  revision: number;
  picture?: StreamPicture;
  canType: boolean;
  canKey: boolean;
  canPaste: boolean;
  send: (picture: StreamPicture, input: BrowserStreamInput, focusID?: string) => string | undefined;
  onLimit: () => void;
}) {
  const target = useRef<HTMLTextAreaElement>(null);
  const confirmed = useRef<StreamFocus>(undefined);
  const waiting = useRef<string>(undefined);
  const queue = useRef<KeyboardInput[]>([]);
  const composing = useRef(false);
  const imeCommit = useRef<string>(undefined);
  const [open, setOpen] = useState(false);
  const [hasFocus, setHasFocus] = useState(false);

  const release = useCallback(() => {
    waiting.current = undefined;
    queue.current.length = 0;
    composing.current = false;
    imeCommit.current = undefined;
    const element = target.current;
    if (element) {
      clearHostInput(element);
      element.blur();
    }
    setOpen(false);
  }, []);

  const revoke = useCallback((id?: string) => {
    if (id !== undefined && confirmed.current?.id !== id) return;
    confirmed.current = undefined;
    setHasFocus(false);
    // An older field can lose focus while awaiting the next pointer receipt.
    if (id !== undefined && waiting.current) return;
    release();
  }, [release]);

  useLayoutEffect(() => {
    revoke();
  }, [active, connectionID, revision, revoke]);

  function configure(element: HTMLTextAreaElement, focus?: Pick<StreamFocus, "inputMode" | "enterKeyHint">) {
    element.inputMode = focus?.inputMode ?? "text";
    if (focus?.enterKeyHint) element.setAttribute("enterkeyhint", focus.enterKeyHint);
    else element.removeAttribute("enterkeyhint");
  }

  function show(focus: Pick<StreamFocus, "inputMode" | "enterKeyHint">) {
    const element = target.current;
    if (!active || !element) return;
    configure(element, focus);
    element.focus({ preventScroll: true });
    if (document.activeElement === element) setOpen(true);
  }

  function beginClick(actionID: string, editable?: StreamEditable) {
    waiting.current = actionID;
    queue.current.length = 0;
    composing.current = false;
    imeCommit.current = undefined;
    if (target.current) clearHostInput(target.current);
    if (editable) show(editable);
  }

  function receive({ actionId, kind, focus }: StreamReceipt) {
    const wasClick = kind === "pointer_click" && waiting.current === actionId;
    if (wasClick) waiting.current = undefined;
    if (!focus) {
      revoke();
      return;
    }
    if (!wasClick && confirmed.current?.id !== focus.id) queue.current.length = 0;
    confirmed.current = focus;
    setHasFocus(true);
    const element = target.current;
    if (element && document.activeElement === element) configure(element, focus);
    else if (wasClick) show(focus);
  }

  function drain() {
    const focus = confirmed.current;
    const action = queue.current[0];
    if (!active || !action || !focus || waiting.current || !picture) return;
    if (send(picture, action, focus.id)) queue.current.shift();
  }

  useLayoutEffect(() => {
    drain();
  });

  function enqueue(action: KeyboardInput) {
    if (!active || !waiting.current && !confirmed.current) return;
    if (action.kind === "key" ? !canKey : action.kind === "clipboard_paste" ? !canPaste : !canType) return;
    if (queue.current.length >= 32 || ("text" in action && new TextEncoder().encode(action.text).length > 4096)) {
      onLimit();
      return;
    }
    queue.current.push(action);
    drain();
  }

  function commit(text: string) {
    if (text) enqueue({ kind: "insert_text", text });
  }

  function input(event: FormEvent<HTMLTextAreaElement>) {
    const native = event.nativeEvent as InputEvent;
    if (composing.current || native.isComposing) return;
    const element = event.currentTarget;
    const recent = imeCommit.current;
    imeCommit.current = undefined;
    const text = native.data ?? element.value.replace(caretAnchor, "");
    clearHostInput(element);
    if (recent === text && (native.inputType === "insertFromComposition" || native.inputType === "insertCompositionText")) return;
    switch (native.inputType) {
      case "deleteContentBackward":
        enqueue({ kind: "key", key: "Backspace" });
        break;
      case "deleteContentForward":
        enqueue({ kind: "key", key: "Delete" });
        break;
      case "insertLineBreak":
      case "insertParagraph":
        enqueue({ kind: "key", key: "Enter" });
        break;
      case "insertFromPaste":
        if (text) enqueue({ kind: "clipboard_paste", text });
        break;
      default:
        commit(text);
    }
  }

  function compositionEnd(event: CompositionEvent<HTMLTextAreaElement>) {
    if (!composing.current) return;
    composing.current = false;
    const text = event.data;
    if (text) imeCommit.current = text;
    clearHostInput(event.currentTarget);
    commit(text);
  }

  function keyDown(event: KeyboardEvent<HTMLTextAreaElement>) {
    if (composing.current || event.nativeEvent.isComposing || event.keyCode === 229
      || event.metaKey || event.ctrlKey || event.altKey || !keys.has(event.key)) return;
    event.preventDefault();
    enqueue({ kind: "key", key: event.key as BrowserStreamKey });
  }

  /** A key chosen from a menu. Without a focused field only Tab and Escape mean something to a page. */
  function press(key: BrowserStreamKey) {
    if (confirmed.current) enqueue({ kind: "key", key });
    else if (active && canKey && picture && (key === "Tab" || key === "Escape")) send(picture, { kind: "key", key });
  }

  function toggle() {
    const element = target.current;
    if (element && document.activeElement === element) release();
    else if (confirmed.current) show(confirmed.current);
  }

  return {
    beginClick, receive, revoke, toggle, press, open, hasFocus, focusID: () => confirmed.current?.id,
    element: <RemoteKeyboard field={target} input={input} keyDown={keyDown} compositionEnd={compositionEnd}
      compositionStart={() => { composing.current = true; imeCommit.current = undefined; }} blur={release} />,
  };
}

function RemoteKeyboard({ field, input, keyDown, compositionStart, compositionEnd, blur }: {
  field: RefObject<HTMLTextAreaElement | null>;
  input: (event: FormEvent<HTMLTextAreaElement>) => void;
  keyDown: (event: KeyboardEvent<HTMLTextAreaElement>) => void;
  compositionStart: () => void;
  compositionEnd: (event: CompositionEvent<HTMLTextAreaElement>) => void;
  blur: () => void;
}) {
  return <textarea ref={field} tabIndex={-1} aria-label="远程网页输入" autoCapitalize="none" autoComplete="off"
    spellCheck={false} rows={1} defaultValue={caretAnchor}
    className="pointer-events-none fixed top-0 left-1/2 size-px overflow-hidden border-0 p-0 text-[16px] opacity-0"
    onInput={input} onKeyDown={keyDown} onCompositionStart={compositionStart} onCompositionEnd={compositionEnd} onBlur={blur} />;
}
