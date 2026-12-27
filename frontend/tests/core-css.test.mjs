import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";

const frontendDir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const stylesDir = path.join(frontendDir, "src", "styles");
const homeViewPath = path.join(frontendDir, "src", "views", "HomeView.tsx");
const coreFiles = new Set(["tokens.css", "layout.css", "components.css"]);
const ignoredFiles = new Set(["app.css", ...coreFiles]);

function extractClassSelectors(cssText) {
  const cleaned = cssText
    .replace(/\/\*[\s\S]*?\*\//g, "")
    .replace(/url\([^)]*\)/gi, "")
    .replace(/"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'/g, "");

  const classes = new Set();
  const re = /([^{};]+)\{/g;
  let match;
  while ((match = re.exec(cleaned)) !== null) {
    const header = match[1].trim();
    if (header.startsWith("@")) {
      continue;
    }
    const classRe = /\.([a-zA-Z_][a-zA-Z0-9_-]*)/g;
    let cls;
    while ((cls = classRe.exec(header)) !== null) {
      classes.add(cls[1]);
    }
  }
  return classes;
}

function collectClasses(files) {
  const result = new Map();
  for (const file of files) {
    const css = fs.readFileSync(path.join(stylesDir, file), "utf8");
    for (const cls of extractClassSelectors(css)) {
      if (!result.has(cls)) {
        result.set(cls, []);
      }
      result.get(cls).push(file);
    }
  }
  return result;
}

test("HomeView className tokens do not depend on lazy-only CSS files", () => {
  const styleFiles = fs
    .readdirSync(stylesDir)
    .filter((f) => f.endsWith(".css"));
  const lazyFiles = styleFiles.filter((f) => !ignoredFiles.has(f));

  const coreClasses = collectClasses([...coreFiles]);
  const lazyClasses = collectClasses(lazyFiles);

  assert.ok(coreClasses.size > 0, "expected core CSS classes to be parsed");
  assert.ok(lazyClasses.size > 0, "expected lazy CSS classes to be parsed");

  const homeSrc = fs.readFileSync(homeViewPath, "utf8");
  const usedClasses = new Set();
  const attrRe = /className="([^"]+)"/g;
  let match;
  while ((match = attrRe.exec(homeSrc)) !== null) {
    for (const token of match[1].split(/\s+/)) {
      if (token) {
        usedClasses.add(token);
      }
    }
  }
  assert.ok(usedClasses.size > 0, "expected HomeView className tokens to be found");

  const lazyOnly = [];
  for (const cls of [...usedClasses].sort()) {
    if (lazyClasses.has(cls) && !coreClasses.has(cls)) {
      lazyOnly.push({ cls, files: lazyClasses.get(cls) });
    }
  }

  assert.deepEqual(
    lazyOnly,
    [],
    `HomeView uses classes only defined in lazy CSS: ${lazyOnly
      .map((item) => `.${item.cls} (${item.files.join(", ")})`)
      .join(", ")}`
  );
});
