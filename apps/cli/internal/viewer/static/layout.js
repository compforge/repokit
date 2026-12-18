"use strict";

// +spec=Layout changes only presentation. Groups never enter ranking, evidence or display limits.
function graphLayout(request, level, focus, kinds) {
  if (request !== "auto") return request;
  if (focus) return "radial";
  if (level === "Component" || (kinds.size === 1 && kinds.has("calls"))) return "layered";
  return level === "All" ? "force" : "grouped";
}

// +spec=Changing the minimum degree only changes visibility, preserving positions and viewport.
function applyDegree(graph, minimum) {
  // Direct display changes keep :visible current for labels in the same frame.
  const nodes = graph.nodes();
  const hidden = nodes.filter(node => node.isParent()
    ? node.children().every(child => child.data("degree") < minimum)
    : node.data("degree") < minimum);
  graph.batch(() => {
    hidden.hide();
    nodes.difference(hidden).show();
  });
}

function groupPath(node) {
  if (node.kind === "Component") return;
  const path = node.location?.path || node.path;
  if (!path || path === ".") return;
  if (node.kind === "Directory" || node.kind === "Document")
    return path.includes("/") ? path.slice(0, path.lastIndexOf("/")) : ".";
  return node.location?.path;
}

function compoundGroups(visible) {
  const members = new Map();
  for (const node of visible) {
    const path = groupPath(node);
    if (!path) continue;
    if (!members.has(path)) members.set(path, []);
    members.get(path).push(node.id);
  }
  const parents = new Map(), boxes = [];
  for (const [path, ids] of members) {
    if (ids.length < 2 || ids.length === visible.length) continue;
    const id = "viewer:group:" + path;
    boxes.push({
      data: { id, caption: path.split("/").slice(-2).join("/"), label: path === "." ? "Repository root" : path },
      classes: "group", selectable: false, grabbable: false,
    });
    for (const member of ids) parents.set(member, id);
  }
  return { parents, boxes };
}

// A source cycle has no zero-indegree vertex. Start at one member of each
// source SCC so directed traversal also reaches these components.
function dependencyRoots(elements) {
  const { components, cut } = elements.tarjanStronglyConnected();
  const incoming = new Set(cut.map(edge => edge.target().id()));
  return components.filter(component => !component.nodes().some(n => incoming.has(n.id())))
    .map(component => component.nodes()[0].id());
}

function arrangeGraph(graph, layout, center) {
  if (!center) return;
  const run = options => graph.layout({ ...options, animate: false, fit: false }).run();
  switch (layout) {
    case "layered":
      run({ name: "breadthfirst", directed: true,
        roots: dependencyRoots(graph.elements()), spacingFactor: 1.35 });
      if (graph.nodes().length > 20) wrapLayers(graph);
      break;
    case "radial": {
      const depth = new Map();
      graph.elements().bfs({ roots: graph.getElementById(center),
        visit(node, edge, prev, index, distance) { depth.set(node.id(), distance); } });
      const outer = Math.max(...depth.values()) + 1;
      run({ name: "concentric", levelWidth: () => 1,
        concentric: n => outer - (depth.get(n.id()) ?? outer), minNodeSpacing: 52 });
      break;
    }
    case "grid":
      run({ name: "grid" });
      break;
    default:
      if (graph.hasCompoundNodes()) arrangeGroups(graph);
      else forceLayout(graph);
  }
  graph.fit(undefined, 32);
}

// Preserve the breadth-first order, wrapping wide layers into separate bands.
function wrapLayers(graph) {
  const rows = new Map();
  const aspect = Math.max(1, graph.width()) / Math.max(1, graph.height());
  const width = Math.max(1, Math.ceil(Math.sqrt(graph.nodes().length * aspect)));
  for (const n of graph.nodes()) {
    const y = n.position("y");
    if (!rows.has(y)) rows.set(y, []);
    rows.get(y).push(n);
  }
  if ([...rows.values()].every(row => row.length <= width)) return;
  let line = 0;
  for (const y of [...rows.keys()].sort((a, b) => a - b)) {
    const row = rows.get(y).sort((a, b) => a.position("x") - b.position("x"));
    for (let i = 0; i < row.length; i += width) {
      const strip = row.slice(i, i + width);
      strip.forEach((node, j) => node.position({ x: (j - (strip.length - 1) / 2) * 155, y: line * 132 }));
      line++;
    }
    line++;
  }
}

function spiral(_, index) {
  const angle = index * Math.PI * (3 - Math.sqrt(5));
  const radius = 155 * Math.sqrt(index);
  return { x: radius * Math.cos(angle), y: radius * Math.sin(angle) };
}

function forceLayout(graph) {
  graph.nodes().positions(spiral);
  graph.layout({
    name: "cose", animate: false, fit: false, randomize: false, numIter: 320,
    idealEdgeLength: 120, nodeRepulsion: 30000, componentSpacing: 120, gravity: 0.35,
  }).run();
  separate(graph.nodes());
  packIslands(graph);
}

// Layout each multi-member group as a single body. A distant caller should
// pull the whole group toward it without stretching the box around one leaf.
function arrangeGroups(graph) {
  const bodies = graph.nodes(":orphan");
  const body = n => n.isChild() ? n.parent().id() : n.id();
  const elements = bodies.map(n => {
    n.children().positions(spiral);
    return { data: { id: n.id(), w: n.outerWidth(), h: n.outerHeight() } };
  });
  for (const edge of graph.edges()) {
    const source = body(edge.source()), target = body(edge.target());
    if (source !== target) elements.push({ data: { source, target } });
  }
  const overview = cytoscape({
    headless: true, styleEnabled: true, elements,
    style: [{ selector: "node", style: { width: "data(w)", height: "data(h)" } }],
    layout: { name: "preset" },
  });
  try {
    forceLayout(overview);
    bodies.positions(n => overview.getElementById(n.id()).position());
  } finally {
    overview.destroy();
  }
}

// Large groups can still intersect when the force iterations stop. Separate
// the bounding boxes along the shallower overlap, keeping each group intact.
function separate(nodes) {
  const boxes = nodes.map(n => ({ ...n.position(), w: n.outerWidth(), h: n.outerHeight() }));
  for (let pass = 0; pass < 64; pass++) {
    let moved = false;
    for (let i = 0; i < boxes.length; i++) {
      const a = boxes[i];
      for (let j = 0; j < i; j++) {
        const b = boxes[j];
        const dx = (a.w + b.w) / 2 + 32 - Math.abs(a.x - b.x);
        const dy = (a.h + b.h) / 2 + 52 - Math.abs(a.y - b.y);
        if (dx < 1 || dy < 1) continue;
        const axis = dx < dy ? "x" : "y";
        const offset = Math.min(dx, dy) * (a[axis] < b[axis] ? -0.55 : 0.55);
        a[axis] += offset;
        b[axis] -= offset;
        moved = true;
      }
    }
    if (!moved) break;
  }
  nodes.positions((_, i) => ({ x: boxes[i].x, y: boxes[i].y }));
}

// CoSE packs disconnected components in rows. With a dominant component,
// use the empty strip beside it for smaller islands instead of a long tail.
function packIslands(graph) {
  const components = graph.elements().components().map(part => part.nodes()).sort((a, b) => b.length - a.length);
  if (components.length < 3 || components[0].length < graph.nodes().length / 2) return;
  const bounds = component => component.boundingBox({ includeLabels: false });
  const main = bounds(components[0]);
  let x = main.x2 + 120, y = main.y1, column = 0;
  for (const island of components.slice(1)) {
    const box = bounds(island);
    if (y + box.h > main.y2 && column) {
      x += column + 100;
      column = 0;
      y = main.y1;
    }
    island.shift({ x: x - box.x1, y: y - box.y1 });
    column = Math.max(column, box.w);
    y += box.h + 100;
  }
}
