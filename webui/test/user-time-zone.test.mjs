import assert from 'node:assert/strict';
import test from 'node:test';
import { deviceTimeZone, needsReport, syncUserTimeZone } from '../src/features/settings/user-time-zone.ts';

const snapshot = (timeZone, source, revision) => ({ timeZone, source, revision, updatedAt: '2026-12-05T08:00:00Z' });

function client(states, { write } = {}) {
  const calls = [];
  let state = states;
  return {
    calls,
    read: async () => { calls.push(['read']); return state; },
    write: async (zone, revision) => {
      calls.push(['write', zone, revision]);
      if (write) return write(zone, revision, (next) => { state = next; });
      state = snapshot(zone, 'device', revision + 1);
      return state;
    },
    classify: (error) => error.kind ? error : { kind: 'other' },
  };
}

const live = () => true;
const signal = () => new AbortController().signal;

test('the device zone is an IANA name, never an offset or Local', () => {
  assert.equal(deviceTimeZone(() => 'Asia/Shanghai'), 'Asia/Shanghai');
  assert.equal(deviceTimeZone(() => 'UTC'), 'UTC');
  assert.equal(deviceTimeZone(() => '+08:00'), undefined);
  assert.equal(deviceTimeZone(() => 'Etc/GMT-8'), undefined);
  assert.equal(deviceTimeZone(() => 'GMT+0800'), undefined);
  assert.equal(deviceTimeZone(() => 'Local'), undefined);
  assert.equal(deviceTimeZone(() => ''), undefined);
  assert.equal(deviceTimeZone(() => { throw new Error('no Intl'); }), undefined);
});

test('a confirmed device zone, even UTC, is not written again; the stand-in UTC is', async () => {
  assert.equal(needsReport(snapshot('UTC', 'device', 1), 'UTC'), false);
  assert.equal(needsReport(snapshot('UTC', 'default', 0), 'UTC'), true);
  const first = client(snapshot('UTC', 'default', 0));
  assert.deepEqual(await syncUserTimeZone(first, 'UTC', signal(), live), snapshot('UTC', 'device', 1));
  assert.deepEqual(first.calls, [['read'], ['write', 'UTC', 0]]);
  const again = client(snapshot('Asia/Shanghai', 'device', 3));
  await syncUserTimeZone(again, 'Asia/Shanghai', signal(), live);
  assert.deepEqual(again.calls, [['read']]);
});

test('moving from Shanghai to New York writes with the current revision', async () => {
  const api = client(snapshot('Asia/Shanghai', 'device', 2));
  const state = await syncUserTimeZone(api, 'America/New_York', signal(), live);
  assert.deepEqual(api.calls, [['read'], ['write', 'America/New_York', 2]]);
  assert.equal(state.revision, 3);
});

test('a conflict takes the other device\'s value and does not write again', async () => {
  const paris = snapshot('Europe/Paris', 'device', 2);
  const api = client(snapshot('Asia/Shanghai', 'device', 1), { write: () => { throw { kind: 'conflict', current: paris }; } });
  assert.deepEqual(await syncUserTimeZone(api, 'Asia/Tokyo', signal(), live), paris);
  assert.deepEqual(api.calls, [['read'], ['write', 'Asia/Tokyo', 1]]);
});

test('a lost response is confirmed by reading, not by writing again', async () => {
  const api = client(snapshot('UTC', 'default', 0), {
    write: (zone, revision, commit) => { commit(snapshot(zone, 'device', revision + 1)); throw { kind: 'transport' }; },
  });
  const state = await syncUserTimeZone(api, 'Asia/Shanghai', signal(), live);
  assert.deepEqual(api.calls, [['read'], ['write', 'Asia/Shanghai', 0], ['read']]);
  assert.equal(needsReport(state, 'Asia/Shanghai'), false);
});

test('a sync that is no longer current writes nothing', async () => {
  let current = true;
  const api = client(snapshot('UTC', 'default', 0));
  api.read = async () => { api.calls.push(['read']); current = false; return snapshot('UTC', 'default', 0); };
  assert.equal(await syncUserTimeZone(api, 'Asia/Shanghai', signal(), () => current), undefined);
  assert.deepEqual(api.calls, [['read']]);
});
