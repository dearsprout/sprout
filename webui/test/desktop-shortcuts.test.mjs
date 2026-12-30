import assert from 'node:assert/strict';
import test from 'node:test';
import { shortcutCommand } from '../src/app/shortcut-map.ts';

const key = (key, mods = {}) => ({ key, metaKey: false, ctrlKey: false, shiftKey: false, altKey: false, ...mods });

test('the Mac client page answers the desktop shortcut table itself', () => {
  const native = { native: true, mac: true };
  assert.equal(shortcutCommand(key('j', { metaKey: true }), native), 'chat');
  assert.equal(shortcutCommand(key('k', { metaKey: true }), native), 'search');
  assert.equal(shortcutCommand(key('f', { metaKey: true }), native), 'search');
  assert.equal(shortcutCommand(key('K', { metaKey: true, shiftKey: true }), native), 'searchChats');
  assert.equal(shortcutCommand(key('t', { metaKey: true }), native), undefined, 'side chats start only from the sidebar');
  assert.equal(shortcutCommand(key('.', { metaKey: true }), native), 'togglePanels');
  assert.equal(shortcutCommand(key('/', { metaKey: true }), native), 'shortcuts');
  assert.equal(shortcutCommand(key('Escape', { shiftKey: true }), native), 'focusComposer');
  assert.equal(shortcutCommand(key('1', { metaKey: true }), native), undefined, 'the original has no page shortcuts');
});

test('a browser tab leaves the keys the browser reserves alone', () => {
  const mac = { native: false, mac: true };
  assert.equal(shortcutCommand(key('k', { metaKey: true }), mac), 'search');
  assert.equal(shortcutCommand(key('K', { metaKey: true, shiftKey: true }), mac), 'searchChats');
  for (const reserved of ['t', 'j', 'f']) assert.equal(shortcutCommand(key(reserved, { metaKey: true }), mac), undefined);
  assert.equal(shortcutCommand(key('k', { ctrlKey: true }), { native: false, mac: false }), 'search');
  assert.equal(shortcutCommand(key('k', { ctrlKey: true }), mac), undefined, 'Ctrl+K on a Mac is the text field shortcut');
});

test('composition and Option combinations never trigger a command', () => {
  const native = { native: true, mac: true };
  assert.equal(shortcutCommand(key('k', { metaKey: true, altKey: true }), native), undefined);
  assert.equal(shortcutCommand({ ...key('k', { metaKey: true }), isComposing: true }, native), undefined);
  assert.equal(shortcutCommand(key('Escape'), native), undefined);
});
