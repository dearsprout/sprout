import assert from 'node:assert/strict';
import test from 'node:test';
import { api, APIError } from '../src/client/api.ts';

test('image import keeps the request identity on retry and scopes the attachment to its session', async () => {
  const originalFetch = globalThis.fetch;
  const file = new File([new Uint8Array([137, 80, 78, 71])], '照片.png', { type: 'image/png' });
  const input = { requestId: 'image-request-1', file, attachToChat: true, caption: '说明' };
  const controller = new AbortController();
  let calls = 0;
  try {
    globalThis.fetch = async (url, options) => {
      assert.equal(url, '/api/v1/sessions/app%2Fone/artifacts/images');
      assert.equal(options.method, 'POST');
      assert.equal(options.signal, controller.signal);
      assert.equal(options.body.get('requestId'), input.requestId);
      assert.equal(options.body.get('attachToChat'), 'true');
      assert.equal(options.body.get('caption'), '说明');
      assert.equal(options.body.get('file').name, '照片.png');
      assert.equal(options.body.has('thumbnail'), false);
      calls += 1;
      if (calls === 1) return new Response('{"error":"unconfirmed"}', { status: 503 });
      return Response.json({ artifact: { id: 'image-1', mediaType: 'image/png', status: 'ready' }, messageId: 'message-1' });
    };
    await assert.rejects(api.importImage('app/one', input, controller.signal), error => error instanceof APIError && error.status === 503);
    const result = await api.importImage('app/one', input, controller.signal);
    assert.equal(result.messageId, 'message-1');
    assert.equal(calls, 2);
  } finally { globalThis.fetch = originalFetch; }
});

test('library image import does not implicitly send a message and honors cancellation', async () => {
  const originalFetch = globalThis.fetch;
  const controller = new AbortController();
  try {
    globalThis.fetch = async (_url, options) => {
      assert.equal(options.body.has('attachToChat'), false);
      controller.abort();
      options.signal.throwIfAborted();
    };
    await assert.rejects(api.importImage('app', { requestId: 'library-1', file: new File(['x'], 'photo.jpg', { type: 'image/jpeg' }),
      attachToChat: false, caption: '' }, controller.signal), { name: 'AbortError' });
  } finally { globalThis.fetch = originalFetch; }
});
