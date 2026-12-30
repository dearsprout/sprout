import assert from 'node:assert/strict';
import test from 'node:test';
import { emojiCatalog, searchEmoji } from '../src/features/chat/emoji-catalog.ts';

test('emoji search follows iOS Unicode-name matching and restores all categories when cleared', () => {
  assert.equal(emojiCatalog.length, 8);
  assert.ok(emojiCatalog.every(group => group.items.length > 0));
  assert.ok(searchEmoji('smiling').flatMap(group => group.items).some(item => item.emoji === '😃'));
  assert.deepEqual(searchEmoji(' smiling '), searchEmoji('SMILING'));
  assert.ok(searchEmoji('👍').flatMap(group => group.items).some(item => item.emoji === '👍'));
  assert.deepEqual(searchEmoji('zzz-no-such-emoji'), []);
  assert.deepEqual(searchEmoji(''), emojiCatalog);
  assert.deepEqual(searchEmoji('   '), emojiCatalog);
});
