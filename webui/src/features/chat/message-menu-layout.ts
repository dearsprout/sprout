/** A 48 pt bar, 12 pt above the bubble, actions 10 pt below. */
export const reactionBarHeight = 48;
export const reactionGap = 12;
export const menuGap = 10;
export const edgeMargin = 12;
export const horizontalMargin = 16;
export const defaultMenuWidth = 250;
export const defaultRowHeight = 44;

export interface MenuRect {
  left: number;
  top: number;
  width: number;
  height: number;
}

export interface MenuViewport {
  left: number;
  top: number;
  width: number;
  height: number;
}

export interface MessageMenuPlacement {
  /** Viewport Y for the top of the raised card. */
  cardTop: number;
  /** Vertical translation of the card from its place in the transcript. */
  shiftY: number;
  /** The card is taller than the room: it starts at the top limit and scrolls, with the action menu over its lower part. */
  scrolls: boolean;
  /** Viewport X/Y of the reaction bar above the card. */
  barLeft: number;
  barTop: number;
  /** Viewport X/Y of the action menu below the card (its reaction badge is hidden meanwhile). */
  menuLeft: number;
  menuTop: number;
}

/**
 * Computes the non-overlapping placement for lifting an existing message card in place,
 * keeping its horizontal position untouched (`shiftX = 0`) and shifting it vertically only
 * when the reaction bar, action menu, scroll container clip, or soft keyboard
 * leaves insufficient room.
 */
export function computeMessageMenuPlacement({
  card,
  viewport,
  scrollBounds,
  own,
  hasReactions,
  barWidth,
  barHeight = reactionBarHeight,
  menuWidth = defaultMenuWidth,
  menuHeight,
}: {
  card: MenuRect;
  viewport: MenuViewport;
  scrollBounds?: { top: number; bottom: number };
  own: boolean;
  hasReactions: boolean;
  barWidth: number;
  barHeight?: number;
  menuWidth?: number;
  menuHeight: number;
}): MessageMenuPlacement {
  const viewTop = viewport.top;
  const viewBottom = viewport.top + viewport.height;
  const viewLeft = viewport.left;
  const viewRight = viewport.left + viewport.width;

  const barReserve = hasReactions ? barHeight + reactionGap : 0;
  const minVisibleTop = Math.max(
    viewTop + edgeMargin + barReserve,
    scrollBounds ? scrollBounds.top + 4 : -Infinity,
  );
  const maxVisibleBottom = Math.min(
    viewBottom - edgeMargin - menuHeight - menuGap,
    scrollBounds ? scrollBounds.bottom - 4 : Infinity,
  );

  const availableHeight = Math.max(60, maxVisibleBottom - minVisibleTop);
  const scrolls = card.height > availableHeight + 0.5;
  const cardTop = scrolls ? minVisibleTop : Math.max(minVisibleTop, Math.min(card.top, maxVisibleBottom - card.height));
  const shiftY = Math.round((cardTop - card.top) * 100) / 100;

  const clampedBarWidth = Math.max(0, Math.min(barWidth, viewport.width - horizontalMargin * 2));
  const barMinLeft = viewLeft + horizontalMargin;
  const barMaxLeft = Math.max(barMinLeft, viewRight - horizontalMargin - clampedBarWidth);
  const barLeft = own
    ? Math.max(barMinLeft, Math.min(card.left + card.width - clampedBarWidth, barMaxLeft))
    : Math.max(barMinLeft, Math.min(card.left, barMaxLeft));
  const barTop = Math.max(viewTop + 4, cardTop - barHeight - reactionGap);

  const clampedMenuWidth = Math.min(menuWidth, Math.max(160, viewport.width - horizontalMargin * 2));
  const menuMinLeft = viewLeft + horizontalMargin;
  const menuMaxLeft = Math.max(menuMinLeft, viewRight - horizontalMargin - clampedMenuWidth);
  const menuLeft = own
    ? Math.max(menuMinLeft, Math.min(card.left + card.width - clampedMenuWidth, menuMaxLeft))
    : Math.max(menuMinLeft, Math.min(card.left, menuMaxLeft));
  // Same bottom margin as `maxVisibleBottom`, so clamping to the screen can never pull the menu over the card.
  const menuTop = Math.min(
    viewBottom - edgeMargin - menuHeight,
    scrolls ? Infinity : cardTop + card.height + menuGap,
  );

  return {
    cardTop,
    shiftY,
    scrolls,
    barLeft,
    barTop,
    menuLeft,
    menuTop,
  };
}

/** The dropdown portal is outside the message container. Read the actual inline buttons at open time. */
export function inlineActions(bar: HTMLElement | null) {
  const shown = (action: string) => Boolean(bar?.querySelector(`[data-inline-action="${action}"] button`)?.getClientRects().length);
  return { copy: shown("copy"), reply: shown("reply"), react: shown("react") };
}
