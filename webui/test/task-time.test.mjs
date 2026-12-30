import { test } from "node:test";
import assert from "node:assert/strict";
import { formatTaskTime, taskTimeZone } from "../src/features/tasks/task-time.ts";

// R5-BUG-01 fixture: due=2035-01-01T16:00:00+08:00, timeZone=UTC, browser in Asia/Shanghai.
const due = "2035-01-01T16:00:00+08:00";

test("list, details and run history share the task zone and label it when it is not the browser's", () => {
  const list = formatTaskTime(due, "UTC", "dateTime", "Asia/Shanghai");
  const run = formatTaskTime("2035-01-01T08:00:00Z", "UTC", "dateTime", "Asia/Shanghai");
  assert.equal(list, run);
  assert.match(list, /^2035\/1\/1 08:00 UTC$/);
  assert.match(formatTaskTime(due, "UTC", "time", "Asia/Shanghai"), /^08:00 UTC$/);
});

test("a task in the browser zone has no label; missing or invalid zones fall back to the browser zone", () => {
  assert.equal(formatTaskTime(due, "Asia/Shanghai", "dateTime", "Asia/Shanghai"), "2035/1/1 16:00");
  assert.equal(formatTaskTime(due, undefined, "dateTime", "Asia/Shanghai"), formatTaskTime(due, "Asia/Shanghai", "dateTime", "Asia/Shanghai"));
  assert.equal(taskTimeZone("Not/AZone", "Asia/Shanghai").labelled, false);
  assert.equal(formatTaskTime("not a date", "UTC"), "");
});

test("the date crosses midnight in the task zone, not the browser zone", () => {
  // 02:00 on 1 January in Shanghai is still 31 December in UTC.
  assert.match(formatTaskTime("2035-01-01T02:00:00+08:00", "UTC", "dateTime", "Asia/Shanghai"), /^2034\/12\/31 18:00 UTC$/);
  // And the other way round for a western zone seen from Shanghai.
  assert.match(formatTaskTime("2035-01-01T03:00:00Z", "America/Los_Angeles", "dateTime", "Asia/Shanghai"), /^2034\/12\/31 19:00 /);
});

test("daylight saving changes the offset label and the wall time around the transition", () => {
  // America/New_York springs forward on 11 March 2035 at 02:00 local.
  const before = formatTaskTime("2035-03-11T06:30:00Z", "America/New_York", "dateTime", "Asia/Shanghai");
  const after = formatTaskTime("2035-03-11T07:30:00Z", "America/New_York", "dateTime", "Asia/Shanghai");
  assert.match(before, /^2035\/3\/11 01:30 GMT-5$/);
  assert.match(after, /^2035\/3\/11 03:30 GMT-4$/);
  // Autumn: 4 November 2035, 01:30 happens twice; the offset tells them apart.
  const first = formatTaskTime("2035-11-04T05:30:00Z", "America/New_York", "dateTime", "Asia/Shanghai");
  const second = formatTaskTime("2035-11-04T06:30:00Z", "America/New_York", "dateTime", "Asia/Shanghai");
  assert.match(first, /01:30 GMT-4$/);
  assert.match(second, /01:30 GMT-5$/);
});

test("aliases of the browser zone are not labelled", () => {
  assert.equal(taskTimeZone("Etc/UTC", "UTC").labelled, false);
});

test("the details subtitle puts the repeat rule and run time in words, and keeps rules it cannot read", async () => {
  const { scheduleSummary } = await import("../src/features/tasks/task-time.ts");
  const due = "2035-01-01T01:00:00Z";
  assert.equal(scheduleSummary({ dueAt: due, cron: "0 9 * * *", timeZone: "Asia/Shanghai" }, "Asia/Shanghai"), "每日 09:00");
  assert.equal(scheduleSummary({ dueAt: due, cron: "0 9 * * 1-5", timeZone: "Asia/Shanghai" }, "Asia/Shanghai"), "工作日 09:00");
  assert.equal(scheduleSummary({ dueAt: due, intervalSeconds: 7_200 }, "Asia/Shanghai"), "每2小时");
  assert.equal(scheduleSummary({ dueAt: due, timeZone: "Asia/Shanghai" }, "Asia/Shanghai"), "2035/1/1 09:00");
  assert.equal(scheduleSummary({ dueAt: due, cron: "*/5 * * * *", timeZone: "UTC" }, "Asia/Shanghai"), "Cron */5 * * * * · UTC");
});
