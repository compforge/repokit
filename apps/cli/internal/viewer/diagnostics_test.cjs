const { test } = require("node:test");
const assert = require("node:assert/strict");
const { readFileSync } = require("node:fs");
const { runInNewContext } = require("node:vm");
const { join } = require("node:path");

// +case=Filtering findings preserves the warning count and separates binding misses from known boundaries.
test("diagnostics filters by channel, category and document", async () => {
  const element = () => ({
    style: {}, value: "", children: [], events: {},
    setAttribute() {},
    addEventListener(name, fn) { this.events[name] = fn; },
    append(...children) { this.children.push(...children); },
    replaceChildren() { this.children = []; },
  });
  const elements = new Map();
  const get = id => {
    if (!elements.has(id)) elements.set(id, element());
    return elements.get(id);
  };
  const document = { getElementById: get, createElement: element, createTextNode: String, querySelectorAll: () => [] };
  const context = { document, AbortController, URLSearchParams, clearTimeout, setTimeout, fetch: () => new Promise(() => {}) };
  const app = readFileSync(join(__dirname, "static/app.js"), "utf8");
  runInNewContext(app, context);
  const scope = {analysis: {level: "O0", candidates: 12}, documents: 10};
  assert.equal(context.analysisSummary(scope), "O0 · Declarations only · 10/12 documents");
  scope.analysis.level = "O1";
  assert.match(context.analysisSummary(scope), /O1 · Cross-file dependencies/);
  const item = (code, path, category, channel) => ({code, category, channel, message: code, location: {path}});
  const categories = {dynamic: 2, environment: 1, unknown: 1, external: 1};
  context.data = {
    state: "ready", version: "x", categories, captureGaps: 1,
    coverage: {diagnostics: 1, missed: 1, analysis: 3},
  };
  const pages = [];
  context.fetch = (path, {signal}) => new Promise(resolve => {
    pages.push({url: new URL(path, "http://localhost"), signal, reply: (items, total) => resolve({
      ok: true, json: async () => ({items, total, limit: 1}),
    })});
  });
  runInNewContext("model = data; renderDiagnostics()", context);
  const evidence = get("typescript-evidence");
  assert.equal(evidence.hidden, true);
  context.data.typeScript = [{bin: "node_modules", packages: 2, bunPackages: 1, files: 4, reusedFiles: 3}];
  context.renderDiagnostics();
  assert.equal(evidence.hidden, false);
  assert.match(evidence.textContent, /node_modules · 2 packages .*4 files .*3 reused/);
  context.data.typeScript.push({bin:"app/node_modules",skipped:"no local declarations"});
  context.renderDiagnostics();
  assert.match(evidence.textContent, /app\/node_modules · skipped .*no local declarations/);
  const codes = () => get("diagnostic-list").children.map(row => row.children[0].textContent);
  const flush = () => new Promise(resolve => setImmediate(resolve));
  const first = pages.at(-1);
  first.reply([item("capture_error", "a.py")], 2);
  await flush();
  assert.deepEqual(codes(), ["capture_error"]);
  assert.equal(get("diagnostic-count").textContent, 2);
  assert.equal(get("channel-all").textContent, "All (6)");
  assert.equal(get("diagnostic-range").textContent, "1–1 of 2");
  get("next-page").onclick();
  const stale = pages.at(-1);
  assert.equal(stale.url.searchParams.get("offset"), "1");
  get("channel-missed").events.click();
  const latest = pages.at(-1);
  assert.equal(stale.signal.aborted, true);
  assert.equal(latest.url.searchParams.get("version"), "x");
  assert.equal(latest.url.searchParams.get("channel"), "missed");
  assert.equal(latest.url.searchParams.get("offset"), "0");
  latest.reply([item("dynamic_call", "b.py", "unknown", "missed")], 1);
  await flush();
  stale.reply([item("wrong", "a.py")], 2);
  await flush();
  assert.deepEqual(codes(), ["dynamic_call"]);
  assert.equal(get("next-page").disabled, true);
  assert.equal(get("diagnostic-count").textContent, 2);
  context.setDiagnosticCategories(categories);
  assert.equal(get("diagnostic-category").children[0].textContent, "All categories (5)");
  get("diagnostic-category").value = "unknown";
  get("diagnostic-category").events.change();
  assert.equal(pages.at(-1).url.searchParams.get("category"), "unknown");
  context.showDiagnostics("a.py", "all");
  assert.equal(pages.at(-1).url.searchParams.get("q"), "a.py");
  assert.equal(pages.at(-1).url.searchParams.get("category"), "");
  assert.equal(pages.at(-1).url.searchParams.get("channel"), "all");
});
