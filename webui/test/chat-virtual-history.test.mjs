import { readFileSync } from "node:fs";
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { buildVirtualLayout, computeVirtualWindow, captureViewportAnchor, restoreViewportAnchor } from '../src/features/chat/virtual-window.ts';
import { prependOlderPage, retainContiguousOlder, redactMessages } from '../src/features/chat/anchored-history.ts';
import { computeMessageMenuPlacement } from '../src/features/chat/message-menu-layout.ts';

const message = (seq) => ({ id: `m${seq}`, seq, role: 'assistant', text: `Message ${seq}`, createdAt: '2026-12-01T08:00:00Z' });
const messages = Array.from({length: 1200}, (_, i) => message(i * 7 + 1));
const keys = messages.map(m => m.id);
const heights = messages.map((_, i) => 44 + (i % 9) * 23);

test('variable-height history mounts a bounded viewport and one pinned menu row', () => {
  const layout = buildVirtualLayout(heights);
  for (let y = 0; y < layout.totalHeight; y += 371) {
    const win = computeVirtualWindow(layout, keys, {scrollTop: y, viewportHeight: 760, pinnedKeys: new Set([keys[20]])});
    assert.ok(win.renderedIndices.length < 55, `rendered ${win.renderedIndices.length} at ${y}`);
    assert.ok(win.renderedIndices.includes(20));
    assert.equal(new Set(win.renderedIndices).size, win.renderedIndices.length);
    const total = win.segments.reduce((sum, s) => sum + (s.kind === 'spacer' ? s.height : heights.slice(s.start,s.end).reduce((a,b)=>a+b,0)),0);
    assert.equal(total, layout.totalHeight);
  }
});

test('prepending variable-height pages preserves the visible message pixel offset', () => {
  const tailKeys = keys.slice(1000), tailHeights = heights.slice(1000);
  const before = buildVirtualLayout(tailHeights);
  const captured = captureViewportAnchor(before, tailKeys, 517, 120);
  const expandedKeys = keys.slice(900), expanded = buildVirtualLayout(heights.slice(900));
  const scroll = restoreViewportAnchor(expanded, new Map(expandedKeys.map((k,i)=>[k,i])), captured, 96);
  const index = expandedKeys.indexOf(captured.key);
  assert.equal(96 + expanded.offsets[index] - scroll, captured.offsetFromViewportTop);
  // A thumbnail above the reader grows after its page is mounted.
  const grown = heights.slice(900); grown[4] += 233;
  const newLayout = buildVirtualLayout(grown);
  const newScroll = restoreViewportAnchor(newLayout,new Map(expandedKeys.map((k,i)=>[k,i])),captured,96);
  assert.equal(newScroll-scroll,233);
});

test('around pagination reaches the start without assuming contiguous event sequences', () => {
  let current = messages.slice(-200), reads = 0;
  let more = true;
  while (more) {
    const anchor = messages.findIndex(m=>m.id===current[0].id);
    // The server's balanced 200-message window favors older on a tie.
    const from = Math.max(0,anchor-100), to = Math.min(messages.length,from+200);
    const result = prependOlderPage({current,anchorID:current[0].id,page:messages.slice(from,to)});
    current = result.messages; more = result.hasMoreOlder;
    assert.equal(new Set(current.map(m=>m.id)).size,current.length);
    assert.ok(++reads<20);
  }
  assert.deepEqual(current.map(m=>m.id), keys);
});

test('duplicate pages stop pagination; a delayed read cannot undo a newer tombstone', () => {
  const current = messages.slice(100,300);
  const repeat = prependOlderPage({current,anchorID:current[0].id,page:current});
  assert.equal(repeat.hasMoreOlder,false);
  const deleted = new Set([messages[50].id]);
  const merged = prependOlderPage({current,anchorID:current[0].id,page:messages.slice(0,200)});
  const tombstone = redactMessages(merged.messages,deleted).find(m=>deleted.has(m.id));
  assert.equal(tombstone.deleted,true); assert.equal(tombstone.text,'');
});

test('latest refresh retains contiguous older pages without inventing a missing interval', () => {
  const older = messages.slice(0,201), previous = messages.slice(200,400);
  assert.equal(retainContiguousOlder(older,previous,messages.slice(250,450))[0].id,keys[0]);
  assert.deepEqual(retainContiguousOlder(older,previous,messages.slice(600,800)),[]);
});

test('reaction strip and actions fit a narrow viewport at either end of a conversation', () => {
  for (const own of [true,false]) for (const top of [-130,30,540,730]) {
    const p = computeMessageMenuPlacement({card:{left:own?180:16,top,width:160,height:90},viewport:{left:0,top:0,width:360,height:760},own,hasReactions:true,barWidth:376,menuHeight:232});
    assert.ok(p.barLeft>=16); assert.ok(p.barLeft+328<=344);
    assert.ok(p.barTop+54<=p.cardTop);
    assert.ok(p.menuTop>=p.cardTop+90);
    assert.ok(p.menuTop+232<=752);
  }
});

test("rows keep their elements while the window moves: no wrapper is keyed by the slice", () => {
  const chat = readFileSync(new URL("../src/features/chat/transcript.tsx", import.meta.url), "utf8");
  assert.doesNotMatch(chat, /key=\{`[^`]*segment\.(?:start|end)/);
});
