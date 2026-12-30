import type { NativeCommand } from "@/lib/native-shell";

/**
 * Desktop keyboard shortcuts as a pure mapping (键盘快捷键): 通用 ⌘J ⌘K ⌘F ⇧⌘K, 窗口管理 ⌘.,
 * 键盘快捷键 ⌘/, 编辑框 ⇧Esc. The page handles them itself; the Mac client's menu only
 * owns ⌘, (设置). Browsers reserve ⌘J and ⌘F, so a browser tab answers only the rest. Side chats start only from the
 * sidebar, so ⌘T (新旁聊) is not bound.
 */
export type KeyInput = { key: string; metaKey: boolean; ctrlKey: boolean; shiftKey: boolean; altKey: boolean; isComposing?: boolean };

const bindings: { command: NativeCommand; key: string; shift?: boolean; browser: boolean }[] = [
  { command: "chat", key: "j", browser: false },
  { command: "search", key: "k", browser: true },
  { command: "search", key: "f", browser: false },
  { command: "searchChats", key: "k", shift: true, browser: true },
  { command: "togglePanels", key: ".", browser: true },
  { command: "shortcuts", key: "/", browser: true },
];

export function shortcutCommand(input: KeyInput, { native, mac }: { native: boolean; mac: boolean }): NativeCommand | undefined {
  if (input.isComposing) return undefined;
  if (input.key === "Escape" && input.shiftKey && !input.metaKey && !input.ctrlKey && !input.altKey) return "focusComposer";
  if (input.altKey) return undefined;
  if (!(mac ? input.metaKey && !input.ctrlKey : input.ctrlKey && !input.metaKey)) return undefined;
  const key = input.key.toLowerCase();
  return bindings.find((item) => (native || item.browser) && item.key === key && Boolean(item.shift) === input.shiftKey)?.command;
}
