import assert from 'node:assert/strict';
import test from 'node:test';
import { cornerSlots, standardLayout, parseTabLayout, placeTabSlot, replaceTabSlot, pruneTabLayout, displacedTabs } from '../src/features/mobile/tab-layout.ts';

test('an app is inserted where it is dropped and pushes the last page out, never the main chat', () => {
  const changed = placeTabSlot(standardLayout, 'app:notes', 'tab:feed');
  assert.deepEqual(changed, ['tab:chat', 'app:notes', 'tab:feed', 'tab:ideas', 'tab:goals']);
  assert.deepEqual(displacedTabs(changed), ['library']);
  const first = placeTabSlot(changed, 'app:other', 'tab:chat');
  assert.ok(first.includes('tab:chat') && first[0] === 'app:other');
  const restored = replaceTabSlot(changed, 'app:notes', 'tab:library');
  assert.deepEqual(displacedTabs(restored), []);
  assert.deepEqual(replaceTabSlot(changed, 'tab:chat', 'tab:library'), changed);
  assert.deepEqual(parseTabLayout(JSON.stringify(changed)), changed);
});

test('reordering inserts and missing apps recover without losing live apps', () => {
  // Recorded: the second row dragged below the fourth leaves the rows between one place higher.
  assert.deepEqual(placeTabSlot(standardLayout, 'tab:feed', 'tab:goals'), ['tab:chat', 'tab:ideas', 'tab:goals', 'tab:feed', 'tab:library']);
  for (const from of standardLayout) for (const to of standardLayout) {
    const moved = placeTabSlot(standardLayout, from, to);
    assert.equal(new Set(moved).size, 5);
    assert.equal(moved.indexOf(from), standardLayout.indexOf(to));
    assert.deepEqual(placeTabSlot(moved, from, standardLayout[standardLayout.indexOf(from)] === from ? moved[standardLayout.indexOf(from)] : from), [...standardLayout]);
  }
  const mixed = ['tab:chat', 'app:gone', 'app:live', 'app:gone-too', 'tab:library'];
  assert.deepEqual(pruneTabLayout(mixed, new Set(['live'])), ['tab:chat', 'tab:feed', 'app:live', 'tab:ideas', 'tab:library']);
});

test('malformed stored layouts cannot remove main chat or introduce invalid identifiers', () => {
  for (const raw of ['{', 'null', '[]', JSON.stringify(['tab:feed', 'tab:ideas', 'tab:goals', 'tab:library', 'app:x']),
    JSON.stringify(['tab:chat', 'tab:chat', 'tab:goals', 'tab:library', 'app:x']),
    JSON.stringify(['tab:chat', 'tab:feed', 'tab:goals', 'tab:library', 'app:a\nb'])]) {
    assert.deepEqual(parseTabLayout(raw), standardLayout);
  }
});

test("with the assistant in the corner the bar shows the first four rows of the sidebar in order", () => {
  assert.deepEqual(cornerSlots(standardLayout), ['tab:chat', 'tab:feed', 'tab:ideas', 'tab:goals']);
  assert.deepEqual(cornerSlots(['tab:library', 'app:notes', 'tab:feed', 'tab:goals', 'tab:chat']), ['tab:library', 'app:notes', 'tab:feed', 'tab:goals']);
  assert.deepEqual(cornerSlots(['tab:feed', 'app:notes', 'tab:ideas', 'tab:goals', 'tab:chat']), ['tab:feed', 'app:notes', 'tab:ideas', 'tab:goals']);
});
