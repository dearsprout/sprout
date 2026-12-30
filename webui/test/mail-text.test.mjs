import { test } from "node:test";
import assert from "node:assert/strict";
import { isAddress, joined, mailDay, mailStamp, mailStatus, ownersProblem, parseAddresses, replyStatus } from "../src/features/mailbox/mail-text.ts";

test("addresses are split on the usual separators and repeated ones are dropped", () => {
  assert.deepEqual(parseAddresses(" a@x.com，B@x.com\nb@x.com; c@y.cn、a@X.com "), ["a@x.com", "B@x.com", "c@y.cn"]);
  assert.deepEqual(parseAddresses(" \n"), []);
});

test("owner addresses must be valid and differ from the mailbox itself", () => {
  assert.equal(isAddress("a@x.com"), true);
  for (const wrong of ["a", "a@x", "@x.com", "a b@x.com", "a@@x.com"]) assert.equal(isAddress(wrong), false, wrong);
  assert.match(ownersProblem(["a@x"], "bot@x.com"), /a@x/);
  assert.match(ownersProblem(["BOT@x.com"], " bot@x.com"), /不能和助理邮箱相同/);
  assert.match(ownersProblem([], "bot@x.com"), /至少/);
  assert.equal(ownersProblem(["me@x.com"], "bot@x.com"), "");
});

test("states read as plain words and unknown ones stay visible", () => {
  assert.equal(joined(mailStatus("skipped"), "无法确认发件人"), "仅收件：无法确认发件人");
  assert.equal(joined(mailStatus("done")), "已处理");
  assert.equal(mailStatus("new_state"), "new_state");
  assert.equal(replyStatus("new_state"), undefined);
});

test("times name today and yesterday, then the date", () => {
  const now = new Date(2026, 11, 27, 9, 0);
  assert.equal(mailStamp(new Date(2026, 11, 27, 8, 5).toISOString(), now), "今天08:05");
  assert.equal(mailDay(new Date(2026, 11, 26, 14, 19).toISOString(), now), "昨天14:19");
  assert.equal(mailDay(new Date(2026, 10, 29, 4, 12).toISOString(), now), "11月29日");
  assert.equal(mailStamp(new Date(2025, 10, 29, 4, 12).toISOString(), now), "2025年11月29日04:12");
  assert.equal(mailDay("bad", now), "");
});
