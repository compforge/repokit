const { test } = require("node:test");
const assert = require("node:assert/strict");
const { readFileSync } = require("node:fs");
const { runInThisContext } = require("node:vm");
const { join } = require("node:path");
const cytoscape = require("./static/vendor/cytoscape.min.js");
const { graphLayout, compoundGroups, arrangeGraph, applyDegree } = runInThisContext(
  "(cytoscape => {\n" + readFileSync(join(__dirname, "static/layout.js"), "utf8") +
    "\nreturn {graphLayout, compoundGroups, arrangeGraph, applyDegree}; })",
)(cytoscape);
const kinds = new Set(["reads", "calls"]);
const auto = (level, focus) => graphLayout("auto", level, focus, kinds);

test("auto uses graph semantics and respects explicit layout choices", () => {
  assert.equal(auto("All"), "force");
  assert.equal(auto("Component"), "layered");
  for (const level of ["Directory", "Document", "Symbol"]) assert.equal(auto(level), "grouped");
  assert.equal(graphLayout("auto", "Symbol", null, new Set(["calls"])), "layered");
  assert.equal(auto("Document", "a"), "radial");
  assert.equal(graphLayout("grid", "Document", "a", kinds), "grid");
});

const symbol = (id, path) => ({ id, kind: "Function", location: { path } });
const edge = (source, target) => ({ data: { source, target } });

function graph(t, nodes, edges, layout, center = nodes[0]?.id) {
  const { boxes, parents } = compoundGroups(layout === "grouped" ? nodes : []);
  const cy = cytoscape({
    headless: true, styleEnabled: true, layout: { name: "preset" },
    elements: [...boxes, ...nodes.map(n => ({ data: { id: n.id, parent: parents.get(n.id) } })), ...edges],
  });
  t.after(() => cy.destroy());
  arrangeGraph(cy, layout, center);
  assert.equal(cy.nodes(":childless").length, nodes.length);
  assert.equal(cy.edges().length, edges.length);
  for (const node of cy.nodes()) {
    assert.ok(Number.isFinite(node.position("x")) && Number.isFinite(node.position("y")));
  }
  return cy;
}

// +case=Visual containers follow physical owners and retain the original cross-file endpoints.
test("compound bounds isolate documents without changing the edges", t => {
  const nodes = ["a", "b", "c", "d"].map((id, i) => symbol(id, i < 2 ? "lib/a.js" : "test/a.js"));
  const cy = graph(t, nodes, [edge("a", "c")], "grouped");
  assert.equal(cy.nodes(":parent").length, 2);
  const a = cy.$id("a").parent(), c = cy.$id("c").parent();
  assert.equal(a.data("label"), "lib/a.js");
  assert.equal(c.data("label"), "test/a.js");
  assert.equal(cy.edges()[0].source().id(), "a");
  assert.equal(cy.edges()[0].target().id(), "c");
  const l = a.boundingBox(), r = c.boundingBox();
  assert.ok(l.x2 < r.x1 || r.x2 < l.x1 || l.y2 < r.y1 || r.y2 < l.y1);
});

// +case=Filtering keeps the hub in place even when all its neighbors disappear.
test("degree hides incident edges and empty groups without moving the viewport", t => {
  const nodes = ["hub", "a", "b", "c"].map((id, i) => symbol(id, i < 2 ? "x.js" : "y.js"));
  const cy = graph(t, nodes, nodes.slice(1).map(n => edge("hub", n.id)), "grouped");
  for (const n of cy.nodes(":childless")) n.data("degree", n.degree());
  const positions = () => cy.nodes(":childless").map(n => ({ ...n.position() }));
  const before = positions(), zoom = cy.zoom(), pan = { ...cy.pan() };
  applyDegree(cy, 2);
  assert.deepEqual(cy.nodes(":visible:childless").map(n => n.id()), ["hub"]);
  assert.equal(cy.nodes(":visible:parent").length, 1);
  assert.equal(cy.edges(":visible").length, 0);
  assert.deepEqual(positions(), before);
  assert.equal(cy.zoom(), zoom);
  assert.deepEqual(cy.pan(), pan);
  applyDegree(cy, 0);
  assert.equal(cy.nodes(":visible:childless").length, 4);
  assert.equal(cy.nodes(":visible:parent").length, 2);
  assert.equal(cy.edges(":visible").length, 3);
  assert.deepEqual(positions(), before);
});

test("directories and documents group by parent and skip redundant containers", () => {
  for (const kind of ["Directory", "Document"]) {
    const nodes = ["lib/a", "lib/b", "src/c"].map(path => ({ kind, path, id: path }));
    const { boxes, parents } = compoundGroups(nodes);
    assert.equal(boxes.length, 1);
    assert.equal(boxes[0].data.label, "lib");
    assert.equal(parents.size, 2);
    assert.equal(compoundGroups(nodes.slice(0, 2)).boxes.length, 0);
  }
});

test("directed layers reach a source cycle, a downstream dependency and an isolate", t => {
  const nodes = ["a", "b", "c", "d"].map(id => ({ id }));
  const cy = graph(t, nodes, [edge("a", "b"), edge("b", "a"), edge("a", "c")], "layered");
  assert.ok(cy.$id("c").position("y") > cy.$id("a").position("y"));
});

test("radial layout centers the requested node even when it ranks last", t => {
  const nodes = ["a", "b", "c"].map(id => ({ id }));
  const cy = graph(t, nodes, [edge("c", "a"), edge("b", "c")], "radial", "c");
  for (const axis of ["x", "y"]) {
    const midpoint = (cy.$id("a").position(axis) + cy.$id("b").position(axis)) / 2;
    assert.ok(Math.abs(cy.$id("c").position(axis) - midpoint) < 1e-6);
  }
});

test("all layouts handle empty and single-node views", t => {
  for (const layout of ["force", "grouped", "grid", "radial", "layered"]) {
    graph(t, [], [], layout);
    graph(t, [{ id: "a" }], [], layout);
  }
});

test("large overviews keep a connected cluster and disconnected islands", t => {
  const nodes = Array.from({length: 110}, (_, i) => ({ id: String(i) }));
  const edges = nodes.slice(1, 105).map(n => edge("0", n.id));
  const cy = graph(t, nodes, edges, auto("All"));
  const xs = cy.nodes().map(n => n.position("x"));
  assert.ok(new Set(xs).size > 50);
});

test("wide dependency layers wrap without crossing the next depth", t => {
  const nodes = Array.from({length: 50}, (_, i) => ({ id: String(i) }));
  const edges = nodes.slice(1, -1).map(n => edge("0", n.id));
  const cy = graph(t, nodes, [...edges, edge("1", "49")], "layered");
  const ys = nodes.slice(1, -1).map(n => cy.$id(n.id).position("y"));
  assert.ok(new Set(ys).size > 1);
  assert.ok(Math.min(...ys) > cy.$id("0").position("y"));
  assert.ok(Math.max(...ys) < cy.$id("49").position("y"));
});
