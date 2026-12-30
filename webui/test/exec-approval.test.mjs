import { test } from "node:test";
import assert from "node:assert/strict";
import { commandDecisions, commandMode } from "../src/features/approvals/exec.ts";

test("local command settings use the policy default only for an empty mode", () => {
  assert.equal(commandMode(), "ask");
  assert.equal(commandMode(""), "ask");
  assert.equal(commandMode("ask"), "ask");
  assert.equal(commandMode("deny"), "deny");
  assert.equal(commandMode("allow"), undefined);
});

test("local commands only offer one-shot approval and denial", () => {
  const order = ["allow_once", "allow_for_this_task", "allow_all_web_access_for_this_task", "allow_always", "deny"];
  assert.deepEqual(commandDecisions({ category: "exec", allowedDecisions: order }, order), ["allow_once", "deny"]);
  assert.deepEqual(commandDecisions({ category: "exec", allowedDecisions: ["deny"] }, order), ["deny"]);
  assert.deepEqual(commandDecisions({ category: "instance", allowedDecisions: order }, order), ["allow_once", "deny"]);
  assert.deepEqual(commandDecisions({ category: "websites", allowedDecisions: order }, order), order);
});
