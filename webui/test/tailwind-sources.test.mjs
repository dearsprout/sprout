import { test } from "node:test";
import assert from "node:assert/strict";
import { readFile, readdir } from "node:fs/promises";
import { createRequire } from "node:module";
import { dirname, join, relative } from "node:path";
import { fileURLToPath } from "node:url";

const webui = fileURLToPath(new URL("..", import.meta.url));
const entry = join(webui, "src/index.css");
// Load Tailwind's compiler and scanner the way @tailwindcss/vite resolves them.
const plugin = createRequire(createRequire(join(webui, "package.json")).resolve("@tailwindcss/vite"));
const { compile } = await import(plugin.resolve("@tailwindcss/node"));
const { Scanner } = plugin("@tailwindcss/oxide");

async function shippedSources() {
  const files = ["index.html"];
  for (const name of await readdir(join(webui, "src"), { recursive: true })) {
    if (/\.(ts|tsx|js)$/.test(name)) files.push(join("src", name));
  }
  return files.sort();
}

// Automatic detection honours .gitignore, so an export under an ignored
// directory once scanned node_modules and shipped 145 kB of unused CSS.
test("Tailwind scans exactly the shipped UI sources, wherever the checkout lives", async () => {
  const compiler = await compile(await readFile(entry, "utf8"), { base: dirname(entry), onDependency() {} });
  assert.equal(compiler.root, "none", "automatic source detection must stay off");
  const scanner = new Scanner({ sources: compiler.sources });
  scanner.scan();
  const scanned = scanner.files.map((file) => relative(webui, file)).sort();
  assert.deepEqual(scanned, await shippedSources());
});
