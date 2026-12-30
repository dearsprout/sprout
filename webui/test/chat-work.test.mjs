import { test } from "node:test";
import assert from "node:assert/strict";
import { cancellableChat } from "../src/client/format.ts";

test("stop selects the running chat ahead of queued chats and background tasks", () => {
  const works = [
    { id: "newer child", kind: "subagent", state: "running" },
    { id: "newer chat", kind: "chat", state: "queued" },
    { id: "older chat", kind: "chat", state: "queued" },
    { id: "running chat", kind: "chat", state: "running" },
  ];
  assert.equal(cancellableChat(works).id, "running chat");
  assert.equal(cancellableChat(works.slice(0, 3)).id, "older chat");
  assert.equal(cancellableChat(works.slice(0, 1)), undefined);
});
