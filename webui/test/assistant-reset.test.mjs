import assert from 'node:assert/strict';
import test from 'node:test';
import { localContentKeys, readAppliedEpoch, resetDecision, saveAppliedEpoch, resetEpochKey } from '../src/features/settings/assistant-reset.ts';

function memory(initial = {}) {
  const values = new Map(Object.entries(initial));
  return {
    getItem: (key) => values.has(key) ? values.get(key) : null,
    setItem: (key, value) => values.set(key, String(value)),
    removeItem: (key) => values.delete(key),
    values,
  };
}

test('a browser that applied no reset counts as epoch 0; only a newer epoch resets it', () => {
  assert.equal(resetDecision(undefined, 1), 'apply');
  assert.equal(resetDecision(undefined, 0), 'ignore');
  assert.equal(resetDecision(2, 3), 'apply');
  assert.equal(resetDecision(3, 3), 'ignore');
  assert.equal(resetDecision(4, 3), 'ignore');
});

test('the applied epoch is stored as a non-negative integer and can be dropped', () => {
  const storage = memory();
  assert.equal(readAppliedEpoch(storage), undefined);
  saveAppliedEpoch(5, storage);
  assert.equal(readAppliedEpoch(storage), 5);
  saveAppliedEpoch(undefined, storage);
  assert.equal(storage.values.has(resetEpochKey), false);
  assert.equal(readAppliedEpoch(memory({ [resetEpochKey]: '-1' })), undefined);
  assert.equal(readAppliedEpoch(memory({ [resetEpochKey]: 'x' })), undefined);
});

test('only local copies of assistant content are cleared, not appearance or layout', () => {
  assert.deepEqual(localContentKeys([
    'sprout.library.pins.v1:["app","a"]', 'sprout.library.opened.v1', 'sprout.library.alias.v1:x',
    'sprout.appearance', 'sprout.mobile.tabLayout.v1', 'sprout.library.layout.v1', 'sprout.resetEpoch.v1',
  ]), ['sprout.library.pins.v1:["app","a"]', 'sprout.library.opened.v1', 'sprout.library.alias.v1:x']);
});
