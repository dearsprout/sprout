import assert from "node:assert/strict";
import { test } from "node:test";
import { fileURLToPath } from "node:url";
import { Window } from "happy-dom";
import { createJiti } from "jiti";
import React, { act, createElement } from "react";
import { createRoot } from "react-dom/client";

const window = new Window({ url: "https://sprout.example/" });
Object.assign(globalThis, { window, document: window.document, React, IS_REACT_ACT_ENVIRONMENT: true });
const jiti = createJiti(import.meta.url, { jsx: true, alias: { "@": fileURLToPath(new URL("../src", import.meta.url)) } });
const { ConnectorMark } = jiti("../src/features/connectors/connector-mark.tsx");

test("only opaque app icons fill the rounded connector tile", t => {
  const host = document.createElement("div");
  const root = createRoot(host);
  t.after(() => act(() => root.unmount()));
  const render = (url) => act(() => root.render(createElement(ConnectorMark, {
    size: 50, connector: { name: "GitHub", icon: { url, darkUrl: url + "?appearance=dark" } }
  })));
  const pixels = new Uint8ClampedArray(16).fill(255);
  t.mock.method(window.HTMLCanvasElement.prototype, "getContext", () => ({
    drawImage() {}, getImageData: () => ({ data: pixels })
  }));
  render("/api/v1/connectors/mail/icon");
  assert.ok(host.firstChild.classList.contains("overflow-hidden"));
  const [light, dark] = host.querySelectorAll("img");
  act(() => light.dispatchEvent(new window.Event("load")));
  assert.equal(light.style.width, "50px");
  assert.equal(light.style.height, "50px");
  pixels[11] = 254;
  act(() => dark.dispatchEvent(new window.Event("load")));
  assert.equal(dark.style.width, "33px");
  assert.equal(light.style.width, "50px");
  render("/api/v1/connectors/github/icon");
  const mark = host.querySelector("img");
  assert.equal(mark.style.width, "33px");
  pixels[3] = 0;
  act(() => mark.dispatchEvent(new window.Event("load")));
  assert.equal(mark.style.height, "33px");
  act(() => mark.dispatchEvent(new window.Event("error")));
  assert.equal(host.textContent, "G");
});
