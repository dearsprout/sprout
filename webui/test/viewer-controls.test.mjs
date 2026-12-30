import assert from 'node:assert/strict';
import test from 'node:test';
import { mayHideViewerControls } from '../src/features/browser/viewer-controls.ts';

const observing = { cloud: true, controller: 'assistant', status: 'ready', previewReady: true,
  pending: false, failed: false, panelOpen: false, background: false };
test('only stable cloud observation can hide controls, never takeover or recovery', () => {
  assert.equal(mayHideViewerControls(observing), true);
  assert.equal(mayHideViewerControls({ ...observing, status: 'running' }), true);
  for (const change of [{ cloud: false }, { controller: 'user' }, { previewReady: false }, { pending: true },
    { failed: true }, { panelOpen: true }, { background: true }, ...['starting', 'waiting_for_user', 'closed', 'failed', 'interrupted'].map(status => ({ status }))]) {
    assert.equal(mayHideViewerControls({ ...observing, ...change }), false, JSON.stringify(change));
  }
});
