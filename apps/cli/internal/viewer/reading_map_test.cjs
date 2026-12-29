const { test } = require("node:test");
const assert = require("node:assert/strict");
const { readFileSync } = require("node:fs");
const { runInNewContext } = require("node:vm");
const { join } = require("node:path");
const { build, degreeStops } = runInNewContext(
  readFileSync(join(__dirname, "static/reading-map.js"), "utf8") + "\n ({ build: buildReadingMap, degreeStops });"
);
const node = (id, kind = "Struct", path = "app.go") => ({ id, name: id, kind, location: { path } });
const edge = (source, target, kind = "reads") => ({ source, target, kind, confidence: "exact" });
const kinds = new Set(["Struct"]);

test("semantic neighbors collapse members and occurrences without inflating degree", () => {
  const nodes = [node("A"), node("B"), node("C"), node("method", "Method"), node("use", "ReadSite")];
  const relations = [edge("A", "method", "contains"), edge("use", "method", "occurs_in"),
    edge("method", "B"), edge("use", "B", "binds_to"), edge("method", "A"), edge("B", "C"), edge("A", "C", "contains")];
  const result = build(nodes, relations, kinds, () => true);
  assert.equal(result.ranked[0].id, "B");
  assert.equal(result.metrics.get("A").neighbors.size, 1);
  assert.equal(result.metrics.get("B").neighbors.size, 2);
  assert.equal(result.links.find(r => r.source === "A" && r.target === "B").evidence.length, 1);
  assert.equal(result.links.some(r => r.source === r.target), false);
});

test("degree stops use distinct neighbors before truncation and count tied hubs", () => {
  const leaves = Array.from({ length: 260 }, (_, i) => node(String(i)));
  const nodes = [node("A"), node("B"), node("isolated"), ...leaves];
  const links = leaves.flatMap(n => [edge("A", n.id), edge(n.id, "A"), edge("B", n.id)]);
  const map = build(nodes, links, kinds, () => true);
  const stops = degreeStops(map);
  assert.deepEqual(Array.from(stops, s => [s.degree, s.count]), [[0, 263], [2, 262], [260, 2]]);
  const empty = degreeStops(build([], [], kinds, () => true));
  assert.deepEqual(Array.from(empty, s => [s.degree, s.count]), [[0, 0]]);
});

test("relation filters preserve ownership; kind filters change the projection", () => {
  const nodes = [node("A"), node("B"), node("m", "Method")];
  const relations = [edge("A", "m", "contains"), edge("m", "B", "calls")];
  const selected = build(nodes, relations, kinds, r => r.kind === "calls");
  assert.equal(selected.metrics.get("A").outgoing.size, 1);
  const empty = build(nodes, relations, kinds, r => r.kind === "reads");
  assert.equal(empty.metrics.get("A").neighbors.size, 0);
  const methods = build(nodes, relations, new Set(["Method", "Struct"]), () => true);
  assert.equal(methods.metrics.get("m").neighbors.size, 1);
  assert.equal(methods.metrics.get("A").neighbors.size, 0);
});

test("supporting code is opt-in and ownership cycles terminate", () => {
  const nodes = [node("A"), node("T", "Struct", "app_test.go"), node("r", "ReadSite")];
  const relations = [edge("T", "A"), edge("r", "r", "occurs_in"), edge("r", "A")];
  const result = build(nodes, relations, kinds, () => true);
  assert.equal(result.ranked.length, 1);
  assert.equal(result.metrics.get("A").neighbors.size, 0);
  const full = build(nodes, relations, kinds, () => true, true);
  assert.equal(full.metrics.get("A").neighbors.size, 1);
});

test("semantic use kinds count neighbors while occurrence bindings do not", () => {
  const nodes = [node("A"), node("B"), node("use", "ReadSite")];
  for (const kind of ["reads", "writes", "uses_type", "captures", "uses_resource"]) {
    const result = build(nodes, [edge("A", "B", kind)], kinds, () => true);
    assert.equal(result.metrics.get("A").neighbors.size, 1, kind);
  }
  const navigation = build(nodes, [edge("use", "A", "occurs_in"), edge("use", "B", "binds_to")], kinds, () => true);
  assert.equal(navigation.metrics.get("A").neighbors.size, 0);
});

const project = runInNewContext(readFileSync(join(__dirname, "static/reading-map.js"), "utf8") + "\n graphAtLevel;");
test("directory roles and level changes preserve the original proofs", () => {
  const snapshot = {
    nodes: [
      {id:"root", kind:"Directory",path:"."}, {id:"child", kind:"Directory",path:"lib"},
      {id:"a",kind:"Document",path:"a.ts"}, {id:"b",kind:"Document",path:"lib/b.ts"},
      node("A","Function","a.ts"),node("B","Function","lib/b.ts"),
    ],
    components: [{root:"."},{root:"lib"},{root:"isolated"}],
    symbolIds:["A","B"],
    relations:[{...edge("A","B","calls"),id:"call"},edge("B","b","located_in"),
      edge("b","child","located_in"),edge("child","root","located_in")],
    documentDependencies:[{...edge("a","b","depends_on"),sourceRelationIds:["call"]}],
    directoryDependencies:[{...edge("root","child","depends_on"),sourceRelationIds:["call"]}],
    componentDependencies:[{source:".",target:"lib",kind:"source",evidence:[
      {path:"a.ts",targetPath:"lib/b.ts",sourceRelationIds:["call"],confidence:"constrained"},
    ]}],
  };
  const components = project(snapshot,"Component");
  assert.equal(components.nodes.length,3);
  assert.equal(components.relations[0].source,"root");
  assert.equal(components.relations[0].confidence,"constrained");
  assert.equal(components.relations[0].sourceRelationIds[0],"call");
  const dirs = project(snapshot,"Directory");
  assert.equal(dirs.relations.length,2);
  assert.equal(dirs.relations.find(r => r.kind === "located_in").source,"child");
  assert.equal(project(snapshot,"All").relations.filter(r => r.kind === "located_in").length,3);
  assert.equal(project(snapshot,"Directory",components.nodes[0]).nodes.length,1);
  const docs = project(snapshot,"Document",dirs.nodes[1]);
  assert.equal(docs.nodes.length,1);
  assert.equal(docs.nodes[0].id,"b");
  assert.equal(docs.relations.length,0);
  const symbols = project(snapshot,"Symbol",docs.nodes[0]);
  assert.equal(symbols.nodes[0].id,"B");
  assert.equal(project(snapshot,"Symbol").relations[0].kind,"calls");
  const files = project(snapshot,"Document");
  assert.equal(files.relations.length,1);
  const map = build(files.nodes,files.relations,new Set(["Document"]),()=>true,false,false);
  assert.equal(map.metrics.get("a").outgoing.size,1);
});
