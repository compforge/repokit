const { test } = require("node:test");
const assert = require("node:assert/strict");
const { readFileSync } = require("node:fs");
const { runInNewContext } = require("node:vm");
const { join } = require("node:path");

// +case=Dynamic calls remain searchable without hiding any capture or binding gaps.
test("diagnostics separates dynamic call coverage and supports document navigation", () => {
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
  const item = (code, path) => ({code, message: code, location: {path}});
  const diagnostics = [item("dynamic_call", "a.py"), item("dynamic_call", "b.py"), item("unresolved_reference", "a.py")];
  context.data = {diagnostics, snapshot: {diagnostics: [item("capture_error", "a.py")]}};
  runInNewContext("model = data; dynamicCount = model.diagnostics.filter(isDynamicCall).length; renderDiagnostics()", context);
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
  assert.deepEqual(codes(), ["capture_error", "unresolved_reference"]);
  assert.equal(get("diagnostic-count").textContent, 2);
  assert.equal(get("dynamic-count").textContent, 2);
  context.showDiagnostics("a.py", true);
  assert.equal(get("dynamic-count").textContent, 1);
  assert.equal(get("diagnostic-count").textContent, 4);
  assert.deepEqual(codes(), ["capture_error", "dynamic_call", "unresolved_reference"]);
  get("include-dynamic").checked = false;
  get("include-dynamic").events.change();
  get("diagnostic-search").value = "dynamic_call";
  get("diagnostic-search").events.input();
  assert.deepEqual(codes(), []);
  assert.equal(get("dynamic-count").textContent, 2);
  assert.equal(diagnostics.length, 3);
  diagnostics[0].category = "unknown";
  diagnostics[0].reason = "receiver_type_unknown";
  diagnostics[1].category = "dynamic";
  diagnostics[2].category = "environment";
  context.setDiagnosticCategories({ dynamic: 1, environment: 1, unknown: 1 });
  assert.equal(get("diagnostic-category").children[0].textContent, "All categories (3)");
  get("diagnostic-search").value = "";
  get("diagnostic-category").value = "unknown";
  get("diagnostic-category").events.change();
  assert.deepEqual(codes(), ["capture_error", "dynamic_call"]);
  assert.equal(get("dynamic-coverage").hidden, true);
  get("diagnostic-search").value = "receiver_type_unknown";
  get("diagnostic-search").events.input();
  assert.deepEqual(codes(), ["dynamic_call"]);
  context.showDiagnostics("a.py");
  assert.equal(get("diagnostic-category").value, "");
  assert.deepEqual(codes(), ["capture_error", "unresolved_reference"]);
});
