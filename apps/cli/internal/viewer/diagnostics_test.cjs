const { test } = require("node:test");
const assert = require("node:assert/strict");
const { readFileSync } = require("node:fs");
const { runInNewContext } = require("node:vm");
const { join } = require("node:path");

// +case=Filtering findings preserves the warning count and separates binding misses from known boundaries.
test("diagnostics filters by channel, category and document", () => {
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
  const context = { document, fetch: () => new Promise(() => {}) };
  const app = readFileSync(join(__dirname, "static/app.js"), "utf8");
  runInNewContext(app, context);
  const scope = {analysis: {level: "O0", candidates: 12}, documents: 10};
  assert.equal(context.analysisSummary(scope), "O0 · Declarations only · 10/12 documents");
  scope.analysis.level = "O1";
  assert.match(context.analysisSummary(scope), /O1 · Cross-file dependencies/);
  const item = (code, path, category, channel) => ({code, category, channel, message: code, location: {path}});
  const categories = {dynamic: 2, environment: 1, unknown: 1, external: 1};
  context.data = {
    categories, snapshot: {diagnostics: [item("capture_error", "a.py")]},
    diagnostics: [item("unresolved_import", "a.py", "environment", "diagnostic")],
    coverage: {diagnostics: 1, missed: 1, analysis: 3},
    remarks: {
      missed: [{...item("dynamic_call", "a.py", "unknown", "missed"), reason: "receiver_type_unknown"}],
      analysis: [
        item("dynamic_call", "b.py", "dynamic", "analysis"),
        item("dynamic_reference", "a.py", "dynamic", "analysis"),
        item("external_reference", "b.py", "external", "analysis"),
      ],
    },
  };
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
  const codes = () => get("diagnostic-list").children.slice(1).map(row => row.children[0].textContent);
  const visible = ["capture_error", "unresolved_import"];
  assert.deepEqual(codes(), visible);
  assert.equal(get("diagnostic-count").textContent, 2);
  assert.equal(get("channel-all").textContent, "All (6)");
  const select = key => get("channel-" + key).events.click();
  select("missed");
  assert.deepEqual(codes(), ["dynamic_call"]);
  select("analysis");
  assert.deepEqual(codes(), ["dynamic_call", "dynamic_reference", "external_reference"]);
  context.showDiagnostics("a.py", "analysis");
  assert.deepEqual(codes(), ["dynamic_reference"]);
  select("all");
  assert.deepEqual(codes(), [...visible, "dynamic_call", "dynamic_reference"]);
  assert.equal(get("diagnostic-count").textContent, 2);
  context.setDiagnosticCategories(categories);
  assert.equal(get("diagnostic-category").children[0].textContent, "All categories (5)");
  get("diagnostic-search").value = "";
  get("diagnostic-category").value = "dynamic";
  get("diagnostic-category").events.change();
  assert.deepEqual(codes(), ["capture_error", "dynamic_call", "dynamic_reference"]);
  get("diagnostic-category").value = "unknown";
  get("diagnostic-category").events.change();
  assert.deepEqual(codes(), ["capture_error", "dynamic_call"]);
  get("diagnostic-search").value = "receiver_type_unknown";
  get("diagnostic-search").events.input();
  assert.deepEqual(codes(), ["dynamic_call"]);
  context.showDiagnostics("a.py");
  assert.equal(get("diagnostic-category").value, "");
  assert.deepEqual(codes(), visible);
});
