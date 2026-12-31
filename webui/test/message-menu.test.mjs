import { test } from 'node:test';
import assert from 'node:assert/strict';
import { inlineActions, computeMessageMenuPlacement, reactionBarHeight, reactionGap, menuGap, edgeMargin } from '../src/features/chat/message-menu-layout.ts';
import { copyPlainText } from '../src/features/chat/copy-text.ts';

test('menu metrics: 48 pt bar, 12 pt above the bubble, actions 10 pt below', () => {
  assert.equal(reactionBarHeight, 48);
  assert.equal(reactionGap, 12);
  assert.equal(menuGap, 10);
  const p = computeMessageMenuPlacement({
    card: { left: 16, top: 400, width: 260, height: 60 }, viewport: { left: 0, top: 0, width: 402, height: 874 },
    own: false, hasReactions: true, barWidth: 370, menuHeight: 232,
  });
  assert.equal(p.shiftY, 0, 'a message with room above and below does not move');
  assert.equal(p.barTop, 400 - 48 - 12);
  assert.equal(p.menuTop, 400 + 60 + 10);
});

test('top, bottom, oversized and keyboard-shrunk viewports never overlap bar, bubble and menu', () => {
  for (const height of [420, 600, 874]) {
    for (const top of [-900, -40, 60, 300, 700, 860]) {
      for (const cardHeight of [44, 180, 2400]) {
        for (const own of [false, true]) {
          const viewport = { left: 0, top: 0, width: 402, height };
          const menuHeight = own ? 188 : 232;
          const p = computeMessageMenuPlacement({
            card: { left: own ? 120 : 16, top, width: 266, height: cardHeight }, viewport,
            scrollBounds: { top: 0, bottom: height - 70 }, own, hasReactions: !own,
            barWidth: 370, menuHeight,
          });
          const label = JSON.stringify({ height, top, cardHeight, own });
          if (!p.scrolls) assert.ok(p.menuTop >= p.cardTop + cardHeight + menuGap - 0.001, `menu below bubble ${label}`);
          assert.ok(p.menuTop + menuHeight <= height - edgeMargin + 0.001, `menu on screen ${label}`);
          if (!own) {
            assert.ok(p.barTop + reactionBarHeight <= p.cardTop - reactionGap + 0.001 || p.barTop === 4, `bar above bubble ${label}`);
            assert.ok(p.barTop + reactionBarHeight < p.menuTop, `bottom message: bar and menu never overlap ${label}`);
          }
          if (p.scrolls) assert.equal(p.menuTop + menuHeight, height - edgeMargin, `menu rests at the bottom ${label}`);
        }
      }
    }
  }
});

test('a message taller than the room scrolls from its first line', () => {
  const p = computeMessageMenuPlacement({
    card: { left: 16, top: -900, width: 300, height: 2400 }, viewport: { left: 0, top: 0, width: 402, height: 874 },
    own: false, hasReactions: true, barWidth: 370, menuHeight: 232,
  });
  assert.equal(p.scrolls, true);
  assert.equal(p.cardTop, edgeMargin + reactionBarHeight + reactionGap, 'the first line stands right below the bar');
});

test('copy uses the Clipboard API when it exists', async () => {
  const written = [];
  assert.equal(await copyPlainText('你好', { clipboard: { writeText: async (t) => { written.push(t); } } }), true);
  assert.deepEqual(written, ['你好']);
});

function fakeDocument(result) {
  const appended = [];
  const ranges = ['previous-range'];
  const selection = {
    get rangeCount() { return ranges.length; }, getRangeAt: (i) => ranges[i],
    removeAllRanges: () => { ranges.length = 0; }, addRange: (r) => { ranges.push(r); },
  };
  const doc = {
    commands: [], ranges, appended,
    body: { appendChild: (el) => { appended.push(el); el.isConnected = true; } },
    activeElement: { focused: 0, focus() { this.focused += 1; } },
    getSelection: () => selection,
    createElement: () => ({
      value: '', style: {}, attrs: {}, selected: false, isConnected: false,
      setAttribute(k, v) { this.attrs[k] = v; }, select() { this.selected = true; },
      setSelectionRange() {}, remove() { this.isConnected = false; },
    }),
    execCommand(command) { this.commands.push([command, appended.at(-1)?.value, appended.at(-1)?.selected]); return result; },
  };
  return doc;
}

test('plain-HTTP fallback copies through a selected textarea and restores selection and focus', async () => {
  const doc = fakeDocument(true);
  const failing = { writeText: async () => { throw new Error('NotAllowedError'); } };
  assert.equal(await copyPlainText('main 合成消息', { clipboard: failing, document: doc }), true);
  assert.deepEqual(doc.commands, [['copy', 'main 合成消息', true]]);
  assert.equal(doc.appended[0].isConnected, false, 'textarea removed');
  assert.deepEqual(doc.ranges, ['previous-range'], 'reader selection restored');
  assert.equal(doc.activeElement.focused, 1, 'focus restored');
  assert.equal(await copyPlainText('x', { document: fakeDocument(false) }), false, 'reports failure so the menu can explain');
  assert.equal(await copyPlainText('x', {}), false);
});

test("more omits only actions that have a visible button beside this message", () => {
  const bar = (visible) => ({
    querySelector: (selector) => {
      const action = selector.match(/data-inline-action="(\w+)"/)[1];
      return action in visible ? { getClientRects: () => visible[action] ? [{}] : [] } : null;
    },
  });
  assert.deepEqual(inlineActions(bar({ copy: true, reply: true })), { copy: true, reply: true, react: false });
  assert.deepEqual(inlineActions(bar({ react: true, reply: true })), { copy: false, reply: true, react: true });
  assert.deepEqual(inlineActions(bar({ react: false, reply: true })), { copy: false, reply: true, react: false });
  assert.deepEqual(inlineActions(bar({ copy: false, reply: false })), { copy: false, reply: false, react: false });
});
