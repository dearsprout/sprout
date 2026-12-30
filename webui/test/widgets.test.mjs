import assert from "node:assert/strict";
import { existsSync, readFileSync } from "node:fs";
import { test } from "node:test";
import { runInNewContext } from "node:vm";
import { assistantBubbleColor } from "../src/features/chat/bubble.ts";
import { api } from "../src/client/api.ts";
import { cardInSight, widgetParts, widgetText, widgetHeight, stateRequest, stateWriter } from "../src/features/chat/widget.ts";

const id = "0123456789abcdef0123456789abcdef";
const token = `[[widget:${id}]]`;
const ref = { kind: "widget", id, sessionId: "mine", title: "磁盘", summary: "使用 2 GB" };

test("only bound assistant placements render, once, before Markdown parsing", () => {
  const msg = { role: "assistant", text: "前" + token + "后" + token, cards: [ref] };
  const parts = widgetParts(msg, "mine");
  assert.deepEqual(parts, ["前", ref, "后"]);
  assert.equal(widgetText(parts), "前使用 2 GB后");
  assert.deepEqual(widgetParts({ ...msg, text: token }, "mine"), [ref]);
  assert.deepEqual(widgetParts(msg, "other"), [msg.text]);
  for (const change of [{ cards: [] }, { inherited: true }, { deleted: true }, { role: "user" },
    { cards: [{ ...ref, kind: "app" }] }, { text: token.toUpperCase() }]) {
    const input = { ...msg, ...change };
    assert.deepEqual(widgetParts(input, "mine"), [input.text]);
  }
});

test("placement preserves unbound text and Markdown", () => {
  const unbound = token.replace(id, "b".repeat(32));
  const message = { role: "assistant", text: token + "**前" + token + "后**" + unbound, cards: [ref] };
  assert.deepEqual(widgetParts(message, "mine"), [ref, "**前后**" + unbound]);
  assert.deepEqual(widgetParts({ ...message, cards: [ref, { ...ref, title: "另一个" }] }, "mine")[0], ref);
  const other = { ...ref, kind: "app" };
  assert.deepEqual(widgetParts({ ...message, cards: [other, other, other, other, ref] }, "mine"), [message.text]);
});

test("stickers show for both roles, in place or after the text, and need no session", () => {
  const sticker = { kind: "sticker", id, title: "开心" };
  const place = `[[sticker:${id}]]`;
  assert.deepEqual(widgetParts({ role: "assistant", text: "好呀" + place, cards: [sticker], inherited: true }), ["好呀", sticker]);
  assert.deepEqual(widgetParts({ role: "assistant", text: "好呀", cards: [sticker] }, "mine"), ["好呀", sticker]);
  assert.deepEqual(widgetParts({ role: "user", text: place, cards: [sticker] }, "mine"), [sticker]);
  assert.deepEqual(widgetParts({ role: "user", text: "看\n" + place, cards: [sticker] }, "mine"), ["看", sticker]);
  assert.deepEqual(widgetParts({ role: "user", text: place }, "mine"), [place]);
  assert.equal(widgetText([sticker]), "[表情包] 开心");
});

test("disposal cancels pending saves without reading or applying stale state", async () => {
  const controller = new AbortController();
  let count = 0;
  const send = stateWriter(0, {
    signal: controller.signal,
    async save(input) { count++; return { ...input, stateVersion: 1 }; },
    read: assert.fail, apply: assert.fail, failed: assert.fail,
  });
  const first = send({ n: 1 });
  void send({ n: 2 });
  controller.abort();
  await first;
  assert.equal(count, 1);
});

test("frame data cannot choose target or bypass state and layout limits", () => {
  const update = { type: "chat-widget-state", action: "set_state", state: { count: 1 }, id: "other" };
  assert.deepEqual(stateRequest(update), { count: 1 });
  const cyclic = {};
  cyclic.link = cyclic;
  for (const value of [null, 1, [], cyclic, { x: "图".repeat(22000) }]) assert.equal(stateRequest({ ...update, state: value }), undefined);
  assert.equal(stateRequest({ ...update, action: "get" }), undefined);
  assert.equal(stateRequest({ ...update, type: "html-widget-state" }), undefined);
  for (const height of [0, -1, NaN, Infinity, "10"]) assert.equal(widgetHeight(height), undefined);
  assert.equal(widgetHeight(99999), 4096);
  assert.equal(widgetHeight(12.2), 13);
});

test("state writes coalesce, CAS conflicts discard stale edits and restore the winning version", async () => {
  const writes = [], applied = [];
  const send = stateWriter(0, {
    async save(input) {
      writes.push(input);
      if (input.state.count === 4) throw new Error("409");
      return { ...input, stateVersion: input.stateVersion + 1 };
    },
    async read() { return { state: { count: 9 }, stateVersion: 5 }; },
    apply: state => applied.push(state),
    failed: assert.fail,
  });
  await Promise.all([send({ count: 1 }), send({ count: 2 }), send({ count: 3 })]);
  assert.deepEqual(writes.map(w => [w.state.count, w.stateVersion]), [[1, 0], [3, 1]]);
  assert.deepEqual(applied, [{ state: { count: 3 }, stateVersion: 2 }]);
  await Promise.all([send({ count: 4 }), send({ count: 5 })]);
  assert.deepEqual(applied.at(-1), { state: { count: 9 }, stateVersion: 5 });
  await send({ count: 10 });
  assert.deepEqual(writes.slice(2).map(w => [w.state.count, w.stateVersion]), [[4, 2], [10, 5]]);
});

test("widget client uses only scoped host routes and includes the confirmed version", async t => {
  const calls = [];
  t.mock.method(globalThis, "fetch", async (url, init) => {
    calls.push([url, init.method || "GET", init.body]);
    return Response.json({});
  });
  await api.widget("a b", id);
  await api.widgetState("a b", id);
  const body = { state: { a: 1 }, stateVersion: 0 };
  await api.saveWidgetState("a b", id, body);
  const path = "/api/v1/sessions/a%20b/widgets/" + id;
  assert.equal(api.widgetShellURL, "/api/v1/widgets/shell");
  assert.deepEqual(calls, [[path, "GET", undefined], [path + "/state", "GET", undefined], [path + "/state", "PUT", JSON.stringify(body)]]);
});

const shell = readFileSync(new URL("../../internal/transport/http/widget_shell.html", import.meta.url), "utf8");
const script = shell.match(/<script>([\s\S]*?)<\/script>/)[1];

test("every template uses the shared shell's card vocabulary without its own frame or scripts", () => {
  const css = shell.match(/<style id="sprout-cards">([\s\S]*?)<\/style>/)[1];
  const styles = new Set(Array.from(css.matchAll(/\.(sc-[a-z-]+)/g), match => match[1]));
  const root = new URL("../../extensions/skills/sprout-widget-design/", import.meta.url);
  const catalog = JSON.parse(readFileSync(new URL("references/catalog.json", root), "utf8"));
  for (const { id, path } of catalog) {
    const fragment = readFileSync(new URL(path, root), "utf8");
    assert.equal(fragment.match(/class="sc-card"/g)?.length, 1, id);
    assert.doesNotMatch(fragment, /<(?:link|style|script)\b|box-shadow/i, id);
    for (const [, classes] of fragment.matchAll(/class="([^"]+)"/g)) {
      for (const name of classes.split(" ")) assert.ok(styles.has(name), id + " uses undefined " + name);
    }
  }
});


test("the host owns the outline and bubble fill, including while the widget loads", () => {
  assert.match(shell, /#root, \.sc-card \{ background: transparent; border: 0; border-radius: 0 \}/);
  assert.doesNotMatch(shell, /--sc-(bg|paper)|#root:not|--sprout-widget-bg/);
  assert.equal(shell.match(/var\(--sprout-widget-bubble\)/g).length, 4);
  const host = readFileSync(new URL("../src/features/chat/chat-widget.tsx", import.meta.url), "utf8");
  assert.match(host, /"--sprout-widget-bubble": assistantBubbleColor\(mobile, dark\)/);
  assert.match(host, /backgroundColor: theme.variables\["--sprout-widget-bubble"\]/);
  const bubble = [...shell.matchAll(/--sprout-widget-bubble: (#\w+)/g)].map(m => m[1]);
  assert.equal(bubble.length, 2);
  const tokens = new URL("../../clients/ios/Sprout/Design/Tokens.swift", import.meta.url);
  if (!existsSync(tokens)) return; // The public repository has no iOS sources to compare with.
  const native = readFileSync(tokens, "utf8").match(/let fill = Color\(light: 0x(\w+), dark: 0x(\w+)\)/).slice(1).map(hex => "#" + hex.toLowerCase());
  assert.deepEqual(bubble, native);
});

test("normal text and tinted status labels keep 4.5:1 contrast across host palettes", () => {
  const rgb = hex => hex.slice(1).match(/../g).map(x => parseInt(x, 16) / 255);
  const mix = (a, b, weight) => a.map((v, i) => weight * v + (1 - weight) * b[i]);
  function luminance(rgb) {
    const [r, g, b] = rgb.map(v => v <= .04045 ? v / 12.92 : ((v + .055) / 1.055) ** 2.4);
    return .2126 * r + .7152 * g + .0722 * b;
  }
  const colors = name => [...shell.matchAll(new RegExp("--sprout-widget-" + name + ": (#[a-f0-9]+)", "g"))].map(m => m[1]);
  const pairs = [...shell.matchAll(/--sc-(accent|up|down|warn): light-dark\((#\w+), (#\w+)\)/g)];
  const share = pattern => Number(shell.match(pattern)[1]) / 100;
  const ink = share(/--sc-ink: color-mix\(in srgb, var\(--sprout-widget-text\) (\d+)%/);
  const muted = share(/--sc-muted: color-mix\(in srgb, var\(--sprout-widget-muted\) (\d+)%/);
  const tints = shell.match(/--sc-tint: light-dark\(color-mix\(in srgb, var\(--sc-fill\) (\d+)%, #ffffff\), color-mix\(in srgb, var\(--sc-fill\) (\d+)%/).slice(1).map(v => v / 100);
  const insets = shell.match(/--sc-inset: light-dark\(#ffffff(\w\w), #ffffff(\w\w)\)/).slice(1).map(v => parseInt(v, 16) / 255);
  const status = share(/currentColor (\d+)%, light-dark\(#ffffff, transparent\)/);
  const fills = [...shell.matchAll(/--sc-fill: light-dark\((#\w+), (#\w+)\)/g)];
  assert.equal(fills.length, 9);
  const contrast = (x, y) => {
    const a = luminance(x), b = luminance(y);
    return (Math.max(a, b) + .05) / (Math.min(a, b) + .05);
  };
  for (const mode of [0, 1]) {
    const accents = [colors("accent")[mode], ...pairs.filter(m => m[1] === "accent").map(m => m[2 + mode])];
    assert.equal(accents.length, 9);
    const semantic = pairs.filter(m => m[1] !== "accent").map(m => rgb(m[2 + mode]));
    for (const base of [colors("bubble")[mode], assistantBubbleColor(true, !!mode), assistantBubbleColor(false, !!mode)]) {
      for (const color of semantic) {
        assert.ok(contrast(color, mix(color, mode ? rgb(base) : [1, 1, 1], status)) >= 4.5, base + " status");
      }
      for (const [i, category] of accents.entries()) {
        const text = mix(rgb(colors("text")[mode]), rgb(category), ink);
        const quiet = mix(rgb(colors("muted")[mode]), text, muted);
        const tinted = mix(rgb(fills[i][1 + mode]), mode ? rgb(base) : [1, 1, 1], tints[mode]);
        for (const bg of [rgb(base), tinted, mix([1, 1, 1], rgb(base), insets[mode])]) {
          for (const fg of [rgb(category), text, quiet, ...semantic]) {
            assert.ok(contrast(bg, fg) >= 4.5, base + " " + category);
          }
        }
      }
    }
  }
});

function fixture({ safari = false } = {}) {
  const sent = [], events = [], styles = new Map();
  let now = 0, timer;
  const frames = [];
  const attributes = new Set();
  const page = { dataset: {}, toggleAttribute: (name, on) => { on ? attributes.add(name) : attributes.delete(name); }, hasAttribute: name => attributes.has(name), style: { setProperty: (name, value) => styles.set(name, value), removeProperty: name => styles.delete(name) } };
  const root = { querySelectorAll: () => [], replaceChildren() {}, getBoundingClientRect: () => ({ height: 61.4 }), scrollHeight: 60 };
  const document = {
    getElementById: () => root, documentElement: page, addEventListener() {},
    createElement: () => ({ content: { querySelectorAll: () => [] } }), head: { append() {} },
  };
  const window = {
    ...safari ? {} : { webkit: { messageHandlers: { sproutWidget: { postMessage: message => sent.push(structuredClone(message)) } } } },
    addEventListener() {}, dispatchEvent: event => events.push(structuredClone(event.detail.state)),
    requestAnimationFrame: callback => frames.push(callback), cancelAnimationFrame: id => { frames[id - 1] = undefined; },
  };
  const port = { postMessage: message => sent.push(structuredClone(message)) };
  runInNewContext(script, {
    window, parent: safari ? { postMessage() {} } : window, navigator: { vendor: "Apple Computer, Inc." }, MessageChannel: class { port1 = port; }, document, performance: { now: () => now },
    setTimeout: (callback, wait) => (timer = { callback, at: now + wait }), clearTimeout: () => { timer = undefined; }, CSS: { supports: () => true }, TextEncoder, requestAnimationFrame: () => assert.fail("hidden frames can suspend animation callbacks"),
    ResizeObserver: class { constructor(fn) { this.resize = fn; } observe() { this.resize(); } },
    Event: class { preventDefault() {} }, MutationObserver: class { observe() {} },
    CustomEvent: class { constructor(type, init) { assert.equal(type, "sprout-widget-state"); this.detail = init.detail; } },
  });
  const pass = ms => { now += ms; if (timer && timer.at <= now) { const { callback } = timer; timer = undefined; callback(); } };
  const paint = () => { for (const callback of frames.splice(0)) callback?.(now); };
  return { sent, events, page, styles, pass, paint, window, api: window.sproutWidget, receive: safari ? data => port.onmessage({ data }) : window.sproutWidgetHost.receive };
}
const nativeFixture = () => fixture();

test("widget interface version stays fixed and invalid states never replace the current value", () => {
  for (const safari of [false, true]) {
    const { api, window, sent, events } = fixture({ safari });
    assert.equal(api.version, 1);
    assert.equal(Reflect.set(api, "version", 2), false);
    assert.equal(Reflect.set(window, "sproutWidget", {}), false);
    const cycle = {};
    cycle.loop = cycle;
    for (const value of [cycle, { n: 1n }, null, [], { text: "字".repeat(22000) }]) {
      assert.throws(() => api.setState(value), { name: "TypeError", code: "invalid_state" });
    }
    assert.deepEqual(Object.keys(api.getState()), []);
    assert.equal(events.length, 0);
    assert.equal(sent.some(m => m.type === "chat-widget-state"), false);
  }
});

test("shared shell native bridge seeds once, clones state, themes in place and ignores stale versions", () => {
  const { sent, events, page, styles, pass, api, receive } = nativeFixture();
  assert.deepEqual(sent, [{ type: "html-preview-shell-ready" }]);
  receive({ type: "html-preview-content", html: "test", theme: "dark", widgetState: {}, widgetStateVersion: 0,
    variables: { "--sprout-widget-font-size": "23px", "--sprout-widget-bubble": "#1f1f1f" } });
  assert.equal(styles.get("--sprout-widget-font-size"), "23px");
  assert.equal(styles.get("--sprout-widget-bubble"), "#1f1f1f");
  assert.deepEqual(sent.slice(1), [{ type: "html-preview-resize", height: 62 }, { type: "html-preview-render-complete", height: 62 }]);
  assert.equal(page.dataset.theme, "dark");
  receive({ type: "html-preview-theme", theme: "light", variables: { "--sprout-widget-text": "red", "--other": "blue" } });
  assert.equal(page.dataset.theme, "light");
  assert.deepEqual([...styles], [["--sprout-widget-text", "red"]]);
  const defaults = api.getState({ clicked: false });
  defaults.clicked = true;
  assert.equal(api.getState({ clicked: true }).clicked, false);
  pass(300);
  api.setState({ clicked: true });
  receive({ type: "html-widget-state", state: { remote: true }, stateVersion: 3 });
  receive({ type: "html-widget-state", state: {}, stateVersion: 2 });
  assert.equal(api.getState().remote, true);
  assert.deepEqual(events, [{ clicked: false }, { clicked: true }, { remote: true }]);
  assert.deepEqual(sent.slice(3).map(m => m.state), [{ clicked: false }, { clicked: true }]);
  assert.throws(() => api.setState([]), /JSON object/);
});

const content = { type: "html-preview-content", html: "test", theme: "light", widgetState: { x: 0 }, widgetStateVersion: 1 };

test("a drag redraws at once, sends its newest state in turn and is not pulled back by an older confirmation", () => {
  const { sent, events, pass, api, receive } = nativeFixture();
  receive(content);
  const states = () => sent.filter(m => m.type === "chat-widget-state").map(m => m.state.x);
  pass(300);
  for (let x = 1; x <= 5; x++) { api.setState({ x }); pass(16); }
  assert.deepEqual(events.map(({ x }) => x), [1, 2, 3, 4, 5]);
  assert.deepEqual(states(), [1]);
  receive({ type: "html-widget-state", state: { x: 1 }, stateVersion: 2 });
  assert.equal(api.getState().x, 5);
  pass(200);
  assert.deepEqual(states(), [1, 5]);
  receive({ type: "html-widget-state", state: { x: 9 }, stateVersion: 4 });
  assert.equal(api.getState().x, 9);
  pass(300);
  api.setState({ x: 10 }); api.setState({ x: 11 });
  receive({ type: "html-widget-state", state: { x: 20 }, stateVersion: 6 });
  pass(300);
  assert.equal(api.getState().x, 20);
  assert.deepEqual(states(), [1, 5, 10]);
});

test("a card out of sight holds its frames until it is back", () => {
  const { paint, window, receive } = nativeFixture();
  receive(content);
  let drawn = 0;
  const draw = () => { drawn++; window.requestAnimationFrame(draw); };
  window.requestAnimationFrame(draw);
  paint(); paint();
  assert.equal(drawn, 2);
  receive({ type: "html-widget-visibility", visible: false });
  paint(); paint(); paint();
  assert.equal(drawn, 3); // The frame already asked for still runs.
  const dropped = window.requestAnimationFrame(() => assert.fail("cancelled"));
  window.cancelAnimationFrame(dropped);
  receive({ type: "html-widget-visibility", visible: true });
  paint(); paint();
  assert.equal(drawn, 5);
});

test("in Safari the chat sends a card its frames, only while the card asks and is in sight", () => {
  const { sent, paint, window, receive } = fixture({ safari: true });
  receive(content);
  let drawn = 0, going = true;
  const draw = () => { drawn++; if (going) window.requestAnimationFrame(draw); };
  window.requestAnimationFrame(draw);
  const asked = () => sent.filter(({ type }) => type === "html-widget-frames").map(({ wanted }) => wanted);
  assert.deepEqual(asked(), [true]);
  paint();
  assert.equal(drawn, 0);
  receive({ type: "html-widget-frame" }); receive({ type: "html-widget-frame" });
  assert.equal(drawn, 2);
  receive({ type: "html-widget-visibility", visible: false });
  receive({ type: "html-widget-frame" });
  assert.equal(drawn, 2);
  receive({ type: "html-widget-visibility", visible: true });
  going = false;
  receive({ type: "html-widget-frame" }); receive({ type: "html-widget-frame" });
  assert.equal(drawn, 3);
  assert.deepEqual(asked(), [true, false]);
});

test("a card moves once a quarter of it or much of the screen shows it", () => {
  const seen = (ratio, height) => cardInSight({ intersectionRatio: ratio, intersectionRect: { height }, rootBounds: { height: 800 } });
  assert.equal(seen(0.1, 40), false);
  assert.equal(seen(0.25, 100), true);
  assert.equal(seen(0.1, 400), true);
});
