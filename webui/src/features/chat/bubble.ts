/** One fill for assistant text, the widget host and the shell's cutouts. */
export function assistantBubbleColor(mobile: boolean, dark: boolean) {
  return mobile ? (dark ? "#2c2c2e" : "#e8e8ea") : (dark ? "#343434" : "#e9eaeb");
}
