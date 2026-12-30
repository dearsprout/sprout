import assert from "node:assert/strict";
import { test } from "node:test";
import { createJiti } from "jiti";
import React from "react";
import { renderToStaticMarkup } from "react-dom/server";

const load = createJiti(import.meta.url, { jsx: { runtime: "automatic" } });
const { CatalogIcon } = load("../src/components/ui/catalog-icon.tsx");

test("idea icons keep their size, fall back on image error and recover on a new name", (t) => {
  let failed;
  t.mock.method(React, "useState", () => [failed, (name) => { failed = name; }]);
  const icon = CatalogIcon({ kind: "idea", name: "books" });
  const html = renderToStaticMarkup(icon);
  assert.match(html, /size-\[42px\]/);
  assert.match(html, /src="\/api\/v1\/icons\/books"/);
  assert.match(html, /object-contain/);
  assert.doesNotMatch(html, /bg-/);
  icon.props.children.props.onError();
  const fallback = renderToStaticMarkup(CatalogIcon({ kind: "idea", name: "books" }));
  assert.doesNotMatch(fallback, /<img/);
  assert.match(fallback, /data-glyph="tab.ideas"/);
  const desktop = renderToStaticMarkup(CatalogIcon({ kind: "idea", name: "bell", desktop: true }));
  assert.match(desktop, /size-11/);
  assert.match(desktop, /src="\/api\/v1\/icons\/bell"/);
});

test("feed icons keep both left margins and fall back to the newspaper", (t) => {
  let failed;
  t.mock.method(React, "useState", () => [failed, (name) => { failed = name; }]);
  for (const desktop of [false, true]) {
    const name = desktop ? "seedling" : "rocket";
    const props = { name, desktop, kind: "feed" };
    const icon = CatalogIcon(props);
    const html = renderToStaticMarkup(icon);
    assert.ok(html.includes(`src="/api/v1/icons/${name}"`));
    assert.match(html, desktop ? /absolute start-\[14px\] top-\[19px\] hidden size-9 md:grid/ : /grid size-10/);
    assert.match(html, /place-items-center/);
    assert.match(html, /object-contain/);
    assert.doesNotMatch(html, /bg-|rounded-/);
    icon.props.children.props.onError();
    const fallback = renderToStaticMarkup(CatalogIcon(props));
    assert.doesNotMatch(fallback, /<img/);
    assert.match(fallback, /data-glyph="tab.feed"/);
  }
});
