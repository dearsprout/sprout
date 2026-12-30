import { test } from "node:test";
import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import { dirname, join, normalize, relative } from "node:path";
import { fileURLToPath } from "node:url";

// Layers, lowest first: lib and client, components, features, app. Type-only imports are free, since they leave
// nothing at run time.
const src = fileURLToPath(new URL("../src", import.meta.url));
const layer = { lib: 0, client: 0, components: 1, features: 2, app: 3 };

function imports() {
  const found = [];
  for (const entry of readdirSync(src, { recursive: true, withFileTypes: true })) {
    if (!/\.tsx?$/.test(entry.name)) continue;
    const file = join(entry.parentPath, entry.name);
    const from = relative(src, file);
    const text = readFileSync(file, "utf8");
    for (const [, type, target] of text.matchAll(/^(?:import|export)(?: (type))?(?: [^;]*?from)? "([^"]+)"/gm)) {
      if (type) continue;
      if (target.startsWith("@/")) found.push([from, target.slice(2)]);
      else if (target.startsWith(".")) found.push([from, normalize(join(dirname(from), target))]);
    }
  }
  return found;
}

test("lower layers never import from higher ones", () => {
  const wrong = imports().filter(([from, to]) => layer[from.split("/")[0]] < layer[to.split("/")[0]]);
  assert.deepEqual(wrong.map((pair) => pair.join(" -> ")), []);
});

test("features do not import each other in a circle", () => {
  const feature = (path) => path.match(/^features\/([^/]+)\//)?.[1];
  const graph = new Map();
  for (const [from, to] of imports()) {
    const [a, b] = [feature(from), feature(to)];
    if (a && b && a !== b) graph.set(a, (graph.get(a) ?? new Set()).add(b));
  }
  const done = new Set();
  const visit = (name, path) => {
    if (path.includes(name)) assert.fail(`${[...path.slice(path.indexOf(name)), name].join(" -> ")}`);
    if (done.has(name)) return;
    for (const next of graph.get(name) ?? []) visit(next, [...path, name]);
    done.add(name);
  };
  for (const name of graph.keys()) visit(name, []);
});
