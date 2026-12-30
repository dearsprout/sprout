import { test } from "node:test";
import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import { Window } from "happy-dom";

globalThis.DOMParser = new Window().DOMParser;
const { cleanDrawing } = await import("../src/features/identity/skin-drawing.ts");
const { applySkin, paintStyle } = await import("../src/lib/skin-theme.ts");

const skins = new URL("../../extensions/skins/", import.meta.url);

test("every built-in icon is drawn whole, in the text colour", () => {
  let count = 0;
  for (const id of ["paper", "soda"]) {
    for (const file of readdirSync(new URL(`${id}/icons/`, skins))) {
      const source = readFileSync(new URL(`${id}/icons/${file}`, skins), "utf8");
      const { viewBox, body } = cleanDrawing(source);
      assert.equal(viewBox, "0 0 26 26");
      assert.equal(body.match(/ d="/g)?.length, source.match(/ d="/g)?.length, `${id} ${file}`);
      count++;
    }
  }
  assert.equal(count, 272);
});

test("an icon can bring only shapes into the page", () => {
  const svg = (inside) => `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 26 26" onload="x()" fill="none">${inside}</svg>`;
  assert.equal(cleanDrawing(svg('<path d="M1 1" onclick="x()" style="fill:red" stroke="currentColor"/>')).body,
    '<g fill="none"><path d="M1 1" stroke="currentColor"></path></g>');
  assert.throws(() => cleanDrawing(svg("<script>x()</script>")));
  assert.throws(() => cleanDrawing(svg('<image href="https://example.com/a.png"/>')));
  assert.throws(() => cleanDrawing('<svg xmlns="http://www.w3.org/2000/svg"><path d="M1 1"/></svg>'));
});

test("a bubble is painted from its plain colour, gradient and picture", () => {
  const paint = { text: "#111111", fill: "#eeeeee" };
  assert.deepEqual(paintStyle(paint), { backgroundColor: "#eeeeee", color: "#111111" });
  const gradient = { angle: 120, stops: [{ color: "#ffffff", at: 0 }, { color: "#dddddd", at: 1 }] };
  assert.equal(paintStyle({ ...paint, gradient }).backgroundImage, "linear-gradient(120deg, #ffffff 0%, #dddddd 100%)");
  assert.equal(paintStyle({ ...paint, image: "/a.png", mode: "tile" }, { "/a.png": "data:x" }).backgroundImage, 'url("data:x")');
  const sliced = paintStyle({ ...paint, image: "/a.png", insets: [4, 5, 6, 7] }, {}, "20px");
  assert.equal(sliced.borderImage, 'url("/a.png") 4 5 6 7 fill / 4px 5px 6px 7px stretch');
  assert.equal(sliced.clipPath, "inset(0 round 20px)");
  assert.doesNotThrow(() => applySkin());
});
