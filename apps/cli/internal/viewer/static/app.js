"use strict";
const $ = (id) => document.getElementById(id);
const make = (tag, text, cls) => {
  const e = document.createElement(tag);
  if (text !== undefined) e.textContent = text;
  if (cls) e.className = cls;
  return e;
};
let model, currentGraph, proofs,
  nodes = new Map(),
  sourceContributions = new Map(),
  mode = { type: "overview" },
  activeTab = "components",
  cy,
  detailEpoch = 0;
const relationGroups = [
  { label: "Dependencies", kinds: ["depends_on", "source", "manifest", "build"], color: "#157b70" },
  { label: "Calls", kinds: ["calls"], color: "#3569c8" },
  { label: "Data", kinds: ["reads", "writes", "captures"], color: "#ba7925" },
  { label: "Resources", kinds: ["uses_resource"], color: "#9a694a" },
  { label: "Bindings", kinds: ["aliases", "decorates", "binds_to"], color: "#b65c86" },
  { label: "Types", kinds: ["uses_type", "extends", "implements", "overrides"], color: "#8556b8" },
  { label: "Modules", kinds: ["imports", "exports"], color: "#258476" },
  { label: "Structure", kinds: ["contains", "encloses", "declares", "occurs_in", "located_in", "in_namespace"], color: "#b65c86" },
  { label: "Other", kinds: [], color: "#788494" },
];
const enabledKinds = new Set();
const enabledNodeKinds = new Set();
let readingMap;
const NODE_LIMIT = 250,
  EDGE_LIMIT = 800;
function notice(message = "") {
  $("notice").textContent = message;
  $("notice").hidden = !message;
}
async function api(path, options) {
  const response = await fetch(path, options);
  if (!response.ok) throw new Error(await response.text());
  return response.json();
}
function accepted(r) {
  return (
    enabledKinds.has(r.kind) &&
    ($("confidence").value === "all" || r.confidence === $("confidence").value)
  );
}
function label(n) {
  return n.path || n.qualifiedName || n.name;
}
// Packages/modules may have several declaring documents and no single location.
function sourcePaths(n) {
  if (!n) return [];
  if (n.location) return [n.location.path];
  return [...(sourceContributions.get(n.id) || [])];
}
function graphNodeLabel(n, grouped) {
  if (n.path) return grouped ? n.path.split("/").at(-1) : n.path;
  const file = n.location?.path?.split("/").slice(-2).join("/");
  return !grouped && file ? `${n.name}\n${file}` : n.name;
}
function sourceLabel(n) {
  if (n.kind === "Directory" || n.kind === "Component") return n.path === "." ? "Repository root" : n.path;
  return n.location ? `${n.location.path}:${n.location.line || 1}` : "Multiple source contributions";
}
function button(text, action) {
  const b = make("button", text);
  b.addEventListener("click", action);
  return b;
}
function analysisSummary(data) {
  const label = {O0: "Declarations only", O1: "Cross-file dependencies", O2: "All supported uses"}[data.analysis.level];
  const scope = data.analysis.components?.length ? " · " + data.analysis.components.join(", ") : "";
  return `${data.analysis.level}${scope} · ${label} · ${data.documents}/${data.analysis.candidates} documents`;
}

function setModel(data) {
  model = data;
  setDiagnosticCategories(data.categories);
  proofs = new Map(data.relations.map(r => [r.id, r]));
  // Index once per snapshot: document aggregation visits every relationship.
  sourceContributions = new Map();
  for (const r of data.relations) {
    if (r.kind !== "declares") continue;
    if (!sourceContributions.has(r.target)) sourceContributions.set(r.target, new Set());
    sourceContributions.get(r.target).add(r.location.path);
  }
  const repository = data.repository;
  $("repo").textContent = repository
    ? `${repository.forge.name}/${repository.path}`
    : data.snapshot.checkout;
  $("repo").title = data.snapshot.checkout;
  $("component-count").textContent = data.components.length;
  $("snapshot").textContent =
    `${analysisSummary(data)}\n${data.snapshot.snapshot}`;
  renderComponents();
  renderDiagnostics();
  selectLevel($("level").value);
  if (!data.snapshot.complete)
    notice("Snapshot has capture gaps. Open Diagnostics for details.");
  else if (data.documents < data.analysis.candidates)
    notice("Some candidate documents were omitted. Check Diagnostics for input limits and read errors.");
}

function explore(level, scope) {
  selectLevel(level, scope);
  if (activeTab !== "graph") activateTab("graph");
}

function selectLevel(level, scope) {
  $("level").value = level;
  $("confidence").value = "all";
  $("search").value = "";
  $("clear-scope").hidden = !scope;
  $("clear-scope").textContent = scope ? scope.path + " ×" : "";
  $("clear-scope").title = "Show the entire repository";
  const data = graphAtLevel(model, level, scope);
  currentGraph = data;
  nodes = new Map(model.nodes.map(n => [n.id, n]));
  for (const n of data.nodes) nodes.set(n.id, n);
  const kinds = [...new Set(data.relations.map((r) => r.kind))].sort();
  enabledKinds.clear();
  $("kinds").replaceChildren();
  for (const kind of kinds) {
    if (level !== "All" || ["calls", "reads", "writes", "uses_type", "captures", "uses_resource", "extends", "implements", "overrides"].includes(kind)) enabledKinds.add(kind);
    const row = make("label"),
      input = make("input");
    input.type = "checkbox";
    input.checked = enabledKinds.has(kind);
    input.addEventListener("change", () => {
      if (input.checked) enabledKinds.add(kind);
      else enabledKinds.delete(kind);
      updateReadingMap();
    });
    row.append(input, document.createTextNode(kind));
    $("kinds").append(row);
  }
  const nodeKinds = [...new Set(data.nodes.map((n) => n.kind))].sort();
  enabledNodeKinds.clear();
  $("node-kinds").replaceChildren();
  const defaults = level !== "All" ? nodeKinds : nodeKinds.some((kind) => ["Struct", "Class", "Interface"].includes(kind))
    ? ["Struct", "Class", "Interface"] : ["Function"];
  for (const kind of nodeKinds) {
    const row = make("label"), input = make("input");
    input.type = "checkbox";
    input.checked = defaults.includes(kind);
    if (input.checked) enabledNodeKinds.add(kind);
    input.addEventListener("change", () => {
      if (input.checked) enabledNodeKinds.add(kind);
      else enabledNodeKinds.delete(kind);
      mode = { type: "overview" };
      updateReadingMap();
    });
    row.append(input, document.createTextNode(kind));
    $("node-kinds").append(row);
  }
  mode = { type: "overview" };
  detailEpoch++;
  $("details").replaceChildren(
    make("h2", "Follow the code."),
    make(
      "p",
      "Select a document, symbol or relationship to inspect its source and evidence.",
    ),
  );
  cy?.destroy();
  cy = undefined;
  updateReadingMap();
  activateTab(activeTab);
}
function updateReadingMap() {
  if (!model) return;
  readingMap = buildReadingMap(currentGraph.nodes, currentGraph.relations, enabledNodeKinds, accepted, $("include-supporting").checked, $("level").value === "All");
  $("degree").value = 0;
  if (mode.id && !readingMap.metrics.has(mode.id)) mode = { type: "overview" };
  renderResults();
  renderGraph();
}
function renderResults() {
  if (!readingMap) return;
  const query = $("search").value.trim().toLowerCase();
  const matches = readingMap.ranked.filter((n) => !query ||
    `${label(n)} ${sourcePaths(n).join(" ")}`.toLowerCase().includes(query));
  $("result-count").textContent = `${matches.length}`;
  const list = $("results");
  list.replaceChildren();
  const limit = query ? 100 : 10;
  for (const [index, n] of matches.slice(0, limit).entries()) {
    const b = button("", () => focusNode(n));
    b.className = "result";
    const metric = readingMap.metrics.get(n.id);
    b.append(
      make("span", `${query ? "" : `${index + 1}. `}${n.name || label(n)}`, "name"),
      make("small", `${n.kind} · ${metric.neighbors.size} neighbors · ${metric.incoming.size} in / ${metric.outgoing.size} out`),
      make("small", sourceLabel(n)),
    );
    list.append(b);
  }
  if (matches.length > limit)
    list.append(make("p", query ? "Showing the first 100 matches. Refine your search." : "Top 10 by distinct semantic neighbors. Search to find other nodes."));
  if (!matches.length) list.append(make("p", "No matching nodes in the selected kinds."));
}
function focusNode(n) {
  mode = { type: "symbol", id: n.id };
  activateTab("graph");
  renderGraph();
  showNode(n);
}
// +spec=`The default graph shows the selected scope; Top 10 is an optional reading view`
function renderGraph() {
  if (!model || !readingMap || activeTab !== "graph") return;
  let visible, title, total;
  if (mode.type === "overview" || mode.type === "top10") {
    total = readingMap.ranked.length;
    visible = readingMap.ranked.slice(0, mode.type === "top10" ? 10 : NODE_LIMIT);
    title = mode.type === "top10" ? "Top 10 · Most connected nodes" : "Repository graph";
  } else {
    const focus = nodes.get(mode.id);
    const adjacent = new Set([mode.id]);
    for (const r of readingMap.links) {
      if (r.source === mode.id) adjacent.add(r.target);
      if (r.target === mode.id) adjacent.add(r.source);
    }
    const candidates = readingMap.ranked.filter((n) => adjacent.has(n.id));
    total = candidates.length;
    visible = candidates.slice(0, NODE_LIMIT);
    // Keep the selected node visible even when its neighbors outrank it.
    if (enabledNodeKinds.has(focus.kind) && !visible.some((n) => n.id === focus.id))
      visible = [focus, ...visible.slice(0, NODE_LIMIT - 1)];
    title = label(focus);
  }
  const layout = graphLayout($("layout").value, $("level").value, mode.id, enabledKinds);
  const { parents, boxes } = compoundGroups(layout === "grouped" ? visible : []);
  const ids = new Set(visible.map((n) => n.id));
  const candidateLinks = readingMap.links.filter((r) => ids.has(r.source) && ids.has(r.target));
  // Keep the edges that explain why a neighbor is here before links among neighbors.
  if (mode.id && candidateLinks.length > EDGE_LIMIT) {
    const incident = edge => edge.source === mode.id || edge.target === mode.id;
    candidateLinks.sort((a, b) => Number(incident(b)) - Number(incident(a)));
  }
  const degree = id => readingMap.metrics.get(id)?.neighbors.size ?? 0;
  const edgeDegree = r => Math.min(degree(r.source), degree(r.target));
  // Reserve the edge budget for the links that survive the highest thresholds.
  if (mode.type === "overview" && candidateLinks.length > EDGE_LIMIT)
    candidateLinks.sort((a, b) => edgeDegree(b) - edgeDegree(a));
  const links = candidateLinks.slice(0, EDGE_LIMIT);
  $("view-title").textContent = title;
  $("overview").classList.toggle("active", mode.type === "top10");
  $("overview").setAttribute("aria-pressed", String(mode.type === "top10"));
  const description = mode.type === "symbol"
    ? "One-hop neighborhood. Double-click a symbol to follow it."
    : mode.type === "top10"
      ? "Top 10 by distinct semantic neighbors across the selected kinds."
      : "Global view of the selected kinds. Size shows connectivity; click a node to explore.";
  const appliedLayout = layout === "grouped" && !boxes.length ? "force" : layout;
  const layoutName = appliedLayout === "force" ? "force-directed" : appliedLayout;
  function showScope(count, edges) {
    const limited = (mode.type !== "top10" && count > NODE_LIMIT) || edges > EDGE_LIMIT;
    const displayed = Math.min(visible.length, count);
    $("scope").textContent =
      `${displayed} / ${count} nodes · ${Math.min(edges, EDGE_LIMIT)} / ${edges} displayed relationships${limited ? " · Display limit reached. Narrow the selected kinds or focus a node." : ""} · ${layoutName} layout · ${description}`;
  }
  $("graph-empty").hidden = visible.length !== 0;
  if (cy) cy.destroy();
  cy = cytoscape({
    container: $("graph"),
    elements: [
      ...boxes,
      ...visible.map((n) => ({
        data: {
          id: n.id,
          parent: parents.get(n.id),
          caption: graphNodeLabel(n, true),
          label: graphNodeLabel(n, parents.has(n.id)),
          kind: n.kind,
          degree: degree(n.id),
          size: 28 + 10 * Math.log2(1 + degree(n.id)),
        },
        classes: n.id === mode.id ? "focus" : "",
      })),
      ...links.map((r) => ({
        data: {
          id: r.id,
          source: r.source,
          target: r.target,
          label:
            r.kind + (r.evidence.length > 1 ? ` · ${r.evidence.length}` : ""),
          evidence: r.evidence,
          color: (relationGroups.find((group) => group.kinds.includes(r.kind)) || relationGroups.at(-1)).color,
        },
        classes: r.evidence.some((e) => e.confidence !== "exact")
          ? "uncertain"
          : "",
      })),
    ],
    style: [
      {
        selector: "node",
        style: {
          shape: "hexagon",
          "background-color": "#6486c4",
          label: "data(label)",
          color: "#334562",
          "font-size": 11,
          "min-zoomed-font-size": 7,
          "text-valign": "bottom",
          "text-margin-y": 8,
          "text-wrap": "wrap",
          "text-max-width": 150,
          "border-width": 2,
          "border-color": "#fff",
        },
      },
      {
        selector: "node:childless",
        style: { width: "data(size)", height: "data(size)" },
      },
      {
        selector:
          'node[kind = "Class"], node[kind = "Struct"], node[kind = "Interface"]',
        style: {
          shape: "diamond",
          "background-color": "#309483",
        },
      },
      {
        selector: 'node[kind = "Function"], node[kind = "Method"]',
        style: { shape: "ellipse" },
      },
      {
        selector: 'node[kind = "Field"]',
        style: { shape: "rectangle" },
      },
      {
        selector: "node.group",
        style: {
          shape: "round-rectangle", "background-color": "#dce8fa", "background-opacity": 0.5,
          "border-color": "#92abcd", "border-width": 1.5, padding: 24,
          "text-valign": "top", "text-margin-y": -6, "text-max-width": 240,
          "min-zoomed-font-size": 9.5, "font-size": 15, "font-weight": 600, color: "#365582",
          "compound-sizing-wrt-labels": "exclude", events: "no",
        },
      },
      {
        selector: "node.focus",
        style: {
          "border-width": 5,
          "border-color": "#b0c8fa",
          "background-color": "#234fb0",
        },
      },
      {
        selector: "edge",
        style: {
          width: links.length > 80 ? 4 : 1.3,
          "line-opacity": links.length > 600 ? 0.38 : 0.8,
          "line-color": "data(color)",
          "target-arrow-color": "data(color)",
          "line-style": "solid",
          "target-arrow-shape": "triangle",
          "curve-style": "bezier",
          label: links.length > 80 ? "" : "data(label)",
          "font-size": 9,
          color: "#687b96",
          "text-background-color": "#f5f7fb",
          "text-background-opacity": 0.9,
          "text-background-padding": "2px",
          "arrow-scale": 0.8,
        },
      },
      {
        selector: "edge.uncertain",
        style: {
          "line-style": "dashed",
        },
      },
      { selector: ".dimmed", style: { opacity: 0.12 } },
      { selector: "edge:selected", style: { label: "data(label)", width: 3 } },
      {
        selector: "node:selected",
        style: {
          "background-color": "#d38639",
        },
      },
    ],
    layout: { name: "preset", fit: false },
    minZoom: 0.005,
    maxZoom: 3,
  });
  arrangeGraph(cy, appliedLayout, mode.id || visible[0]?.id);
  bindZoom(cy);
  bindDegree(cy, candidateLinks, edgeDegree, total, showScope);
  cy.on("tap", "node:childless", (event) => {
    const n = nodes.get(event.target.id());
    showNode(n);
  });
  cy.on("dbltap", "node:childless", (event) => focusNode(nodes.get(event.target.id())));
  cy.on("tap", "edge", (event) => showRelations(event.target.data("evidence")));
  cy.on("mouseover", "node:childless", (event) => {
    cy.elements().addClass("dimmed");
    const nearby = event.target.closedNeighborhood();
    nearby.union(nearby.nodes().parents()).removeClass("dimmed");
  });
  cy.on("mouseout", "node", () => cy.elements().removeClass("dimmed"));
}

function bindDegree(graph, links, edgeDegree, total, showScope) {
  const drawLabels = overviewLabels(graph);
  const slider = $("degree");
  $("degree-control").hidden = mode.type !== "overview";
  $("back-to-graph").hidden = mode.type !== "symbol";
  slider.oninput = null;
  if (mode.type !== "overview") {
    showScope(total, links.length);
    drawLabels();
    return;
  }

  const stops = degreeStops(readingMap);
  // Count links by the lower endpoint degree once, outside the drag handler.
  const counts = new Map();
  for (const link of links) {
    const degree = edgeDegree(link);
    counts.set(degree, (counts.get(degree) || 0) + 1);
  }
  slider.max = stops.length - 1;
  slider.disabled = stops.length === 1;
  slider.oninput = () => {
    const { degree, count } = stops[slider.valueAsNumber];
    $("degree-value").textContent = `≥ ${degree}`;
    $("degree-count").textContent = `${count} / ${total} nodes match`;
    slider.setAttribute("aria-valuetext", `At least ${degree} neighbors, ${count} matching nodes`);
    applyDegree(graph, degree);
    let edges = 0;
    for (const [minimum, number] of counts) {
      if (minimum >= degree) edges += number;
    }
    showScope(count, edges);
    drawLabels();
  };
  slider.oninput();
}

function bindZoom(graph) {
  function update() {
    const level = graph.zoom();
    $("zoom-value").textContent = (level * 100).toFixed(level < 0.1 ? 1 : 0) + "%";
    $("zoom-in").disabled = level >= graph.maxZoom();
    $("zoom-out").disabled = level <= graph.minZoom();
  }
  function zoom(factor) {
    const level = Math.max(graph.minZoom(), Math.min(graph.maxZoom(), graph.zoom() * factor));
    graph.zoom({ level, renderedPosition: { x: graph.width() / 2, y: graph.height() / 2 } });
  }
  $("zoom-in").onclick = () => zoom(1.25);
  $("zoom-out").onclick = () => zoom(0.8);
  graph.on("zoom", update);
  update();
}

// When native labels are too small, keep a few readable landmarks at screen
// size. Inspecting a node takes priority over every other caption.
function overviewLabels(graph) {
  const overlay = $("graph-labels");
  const groups = graph.nodes(":parent");
  const landmarks = groups.length
    ? groups.sort((a, b) => b.children().length - a.children().length).union(graph.nodes(":orphan:childless"))
    : graph.nodes(":childless");
  const candidates = graph.nodes(".focus").union(landmarks);
  let hovered;
  function draw() {
    overlay.replaceChildren();
    if (graph.zoom() >= 7 / 11) return;
    const placed = [];
    for (const node of hovered?.visible() ? [hovered] : candidates.filter(":visible").slice(0, 16)) {
      const { x, y } = node.renderedPosition();
      const offset = node.renderedHeight() / 2;
      const top = node.isParent() || y + offset + 22 > graph.height() ? y - offset - 19 : y + offset + 3;
      if (top < 0 || top > graph.height() - 19 || x < 0 || x > graph.width()) continue;
      const left = Math.max(74, Math.min(graph.width() - 74, x));
      if (placed.some(p => Math.abs(p.left - left) < 152 && Math.abs(p.top - top) < 32)) continue;
      const label = make("span", node.data("caption"), "graph-caption");
      label.style.left = left + "px";
      label.style.top = top + "px";
      overlay.append(label);
      placed.push({ left, top });
      if (placed.length === 8) break;
    }
  }
  graph.on("viewport resize drag", draw);
  graph.on("mouseover", "node:childless", e => { hovered = e.target; draw(); });
  graph.on("mouseout", "node:childless", () => { hovered = undefined; draw(); });
  return draw;
}

// +spec=`Component, graph and diagnostics have separate panels sharing one snapshot`
function activateTab(name) {
  activeTab = name;
  if (model) {
    $("stats").textContent = name === "components"
      ? `${model.components.length} components`
      : name === "diagnostics"
        ? diagnosticStats()
        : `${model.documents} documents · ${model.nodes.length} nodes · ${model.relations.length} relations`;
  }
  for (const tab of document.querySelectorAll('[role="tab"]')) {
    const selected = tab.id === `tab-${name}`;
    tab.setAttribute("aria-selected", String(selected));
    tab.tabIndex = selected ? 0 : -1;
    $(tab.getAttribute("aria-controls")).hidden = !selected;
  }
  if (name === "graph") {
    if (cy) cy.resize();
    else renderGraph();
  }
}
// +spec=`Each component is nested under its nearest containing component root`
function renderComponents() {
  const panel = $("component-list");
  panel.replaceChildren();
  if (!model.components.length) {
    panel.append(make("li", "No components identified in this snapshot."));
    return;
  }
  const entries = new Map();
  const components = [...model.components].sort((a, b) => a.root.localeCompare(b.root));
  for (const component of components) {
    const row = make("li", undefined, "component-node");
    const item = make("article", undefined, "component-card");
    item.append(
      make("h2", component.name === "." ? "Repository root" : component.name),
      make("span", component.language || "Unknown language", "badge"),
    );
    const metadata = make("div", undefined, "component-metadata");
    const root = make("div"), manifests = make("div"), tools = make("div");
    root.append(make("h3", "Root directory"), make("p", component.root, "meta"));
    manifests.append(make("h3", "Manifests"));
    for (const manifest of component.manifests || [])
      manifests.append(make("p", manifest, "meta"));
    if (!component.manifests?.length)
      manifests.append(make("p", "Identified by Makefile."));
    tools.append(make("h3", "Tools"));
    for (const tool of component.tools || []) {
      tools.append(
        make("p", `${tool.name}${tool.version ? "@" + tool.version : ""}`, "meta"),
        make("p", (component.toolEvidence?.[tool.name] || []).join(", "), "meta"),
      );
    }
    if (!component.tools?.length)
      tools.append(make("p", "No development tool identified."));
    metadata.append(root, manifests, tools);
    if (component.depot) {
      const depot = make("div");
      depot.append(make("h3", "Depot"));
      for (const bin of component.depot.bins)
        depot.append(make("p", `${bin.path} · ${bin.kind}`, "meta"));
      metadata.append(depot);
    }
    item.append(metadata, button("Explore directories", () =>
      explore("Directory", {kind: "Component", path: component.root})));
    const children = make("ul", undefined, "component-children");
    children.hidden = true;
    row.append(item, children);
    entries.set(component.root, { row, children });
  }
  for (const component of components) {
    const parent = components.reduce((nearest, candidate) => {
      if (candidate.root === component.root) return nearest;
      const contains = candidate.root === "." || component.root.startsWith(candidate.root + "/");
      return contains && (!nearest || nearest.root === "." || candidate.root.length > nearest.root.length) ? candidate : nearest;
    }, undefined);
    const target = parent ? entries.get(parent.root).children : panel;
    target.hidden = false;
    target.append(entries.get(component.root).row);
  }
}
function showNode(n) {
  const epoch = ++detailEpoch,
    panel = $("details");
  panel.replaceChildren();
  panel.append(
    make("span", n.kind, "badge"),
    make("h2", label(n)),
    make("p", sourceLabel(n), "meta"),
  );
  const path = n.path || n.location?.path;
  const component = path ? ownerOf(model.components, path) : undefined;
  if (n.path === ".") panel.append(make("span", "Repository root", "badge"));
  if (n.kind === "Directory" && component?.root === path) {
    panel.append(make("span", "Component root", "badge"));
    panel.append(button("View component dependencies", () => {
      explore("Component");
      const root = currentGraph.nodes.find(c => c.path === path);
      if (root) focusNode(root);
    }));
  }
  if (n.tags?.length) panel.append(make("p", `Tags: ${n.tags.join(", ")}`, "meta"));
  panel.append(
    make(
      "p",
      component
        ? `Component: ${component.name} · ${component.language || "unknown language"}`
        : "No owning component",
      "meta",
    ),
  );
  const metric = readingMap.metrics.get(n.id);
  if (metric) {
    panel.append(make("p", `${metric.neighbors.size} distinct semantic neighbors · ${metric.incoming.size} incoming · ${metric.outgoing.size} outgoing`, "meta"));
    panel.append(button("Explore this neighborhood", () => focusNode(n)));
  }
  for (const doc of (n.documentation || []).slice(0, 2))
    panel.append(make("p", doc.text));
  for (const marker of n.markers || [])
    panel.append(make("div", `${marker.kind}: ${marker.text}`, "item"));
  if (n.kind === "Component") {
    panel.append(button("Explore directories", () => explore("Directory", n)));
  } else if (n.kind === "Directory") {
    panel.append(button("Explore documents", () => explore("Document", n)));
  } else if (n.kind === "Document") {
    panel.append(button("Explore symbols", () => explore("Symbol", n)));
  }
  const incoming = currentGraph.relations.filter((r) => r.target === n.id),
    outgoing = currentGraph.relations.filter((r) => r.source === n.id);
  panel.append(
    make("h3", `${incoming.length} incoming · ${outgoing.length} outgoing`),
  );
  panel.append(
    button("Inspect relationships", () =>
      showRelations([...incoming, ...outgoing]),
    ),
  );
  if (n.kind === "Component") return;
  if (n.kind === "Directory") {
    panel.append(make("h3", "Captured children"));
    for (const r of incoming.filter((r) => r.kind === "located_in")) {
      const child = nodes.get(r.source);
      if (child) panel.append(button(label(child), () => focusNode(child)));
    }
    return;
  }
  if (!n.location) {
    panel.append(make("h3", "Contributing documents"));
    for (const path of sourcePaths(n)) {
      const doc = model.nodes.find((node) => node.kind === "Document" && node.location.path === path);
      if (doc) panel.append(button(path, () => focusNode(doc)));
    }
    return;
  }
  for (const [channel, records] of Object.entries(graphFindings())) {
    const count = records.filter(d => d.location.path === n.location.path).length;
    if (count)
      panel.append(button(channelLabels[channel] + " (" + count + ")", () => showDiagnostics(n.location.path, channel)));
  }
  panel.append(make("h3", "Captured source"));
  const pre = make("pre", "Loading…", "source");
  panel.append(pre);
  const requestedSnapshot = model.snapshot.snapshot;
  api(
    "/api/source?" +
      new URLSearchParams({
        snapshot: requestedSnapshot,
        path: n.location.path,
        from: String(Math.max(1, (n.location.line || 1) - 5)),
      }),
  )
    .then((result) => {
      if (epoch !== detailEpoch) return;
      pre.replaceChildren();
      result.lines.forEach((line, index) => {
        const number = result.from + index,
          row = make("span", undefined, "line");
        if (
          n.kind !== "Document" &&
          number >= n.location.line &&
          number <= n.location.endLine
        )
          row.classList.add("selected");
        row.append(make("b", String(number)), document.createTextNode(line));
        pre.append(row);
      });
      if (result.from > 1 || result.lines.length < result.total)
        panel.append(
          make(
            "p",
            `Lines ${result.from}–${result.from + result.lines.length - 1} of ${result.total}. Source is from this graph's snapshot.`,
          ),
        );
    })
    .catch((err) => {
      if (epoch === detailEpoch) pre.textContent = err.message;
    });
}
function showRelations(relations) {
  ++detailEpoch;
  const panel = $("details");
  panel.replaceChildren(
    make("h2", "Relationship evidence"),
    make(
      "p",
      `${relations.length} relations. Confidence is evidence strength, not probability.`,
    ),
  );
  for (const r of relations.slice(0, 100)) {
    const item = make("div", undefined, "item");
    item.append(
      make("span", r.kind, "badge"),
      make("span", r.confidence, `badge ${r.confidence}`),
    );
    for (const [index, id] of [r.source, r.target].entries()) {
      const n = nodes.get(id);
      if (n) item.append(button(label(n), () => {
        if (!currentGraph.nodes.includes(n)) selectLevel("All");
        showNode(n);
      }));
      if (index === 0) item.append(make("span", " → "));
    }
    if (r.targetPath) item.append(make("p", r.location.path + " → " + r.targetPath, "meta"));
    else if (r.location?.path) item.append(make("p", r.location.path + ":" + r.location.line, "meta"));
    if (r.declaration) item.append(make("p", r.declaration));
    if (r.sourceRelationIds?.length) {
      const originals = r.sourceRelationIds.map(id => proofs.get(id)).filter(Boolean);
      item.append(button("View source evidence (" + originals.length + ")", () => showRelations(originals)));
    }
    if (r.targetPath) {
      const doc = model.nodes.find(n => n.kind === "Document" && n.path === r.location.path);
      if (doc) item.append(button("Open " + doc.path, () => {
        selectLevel("Document");
        showNode(doc);
      }));
    }
    for (const proof of r.evidence || []) {
      const support = proof.location ? ` · ${proof.location.path}:${proof.location.line}` : "";
      item.append(make("p", `${proof.basis} · ${proof.confidence}${support}`, "meta"));
    }
    panel.append(item);
  }
  if (relations.length > 100)
    panel.append(
      make(
        "p",
        "Showing the first 100 relations. Focus a symbol for a smaller set.",
      ),
    );
}
const channelLabels = {diagnostic: "Diagnostics", missed: "Unresolved", analysis: "Boundaries", all: "All"};
let diagnosticChannel = "diagnostic";
function graphFindings() {
  return {diagnostic: model.diagnostics, missed: model.remarks.missed, analysis: model.remarks.analysis};
}
function diagnosticStats() {
  return model.snapshot.diagnostics.length + " capture gaps · " +
    model.coverage.diagnostics + " graph diagnostics · " + model.coverage.missed + " unresolved · " +
    model.coverage.analysis + " boundaries";
}
function setDiagnosticCategories(counts) {
  const select = $("diagnostic-category");
  const previous = select.value;
  select.replaceChildren();
  for (const [key, count] of [["", Object.values(counts).reduce((sum, n) => sum + n, 0)], ...Object.entries(counts)]) {
    const option = make("option", (key || "All categories") + " (" + count + ")");
    option.value = key;
    select.append(option);
  }
  select.value = previous;
}
function showDiagnostics(path = "", channel = "diagnostic") {
  $("diagnostic-category").value = "";
  diagnosticChannel = channel;
  $("diagnostic-search").value = path;
  renderDiagnostics();
  activateTab("diagnostics");
}
function renderDiagnostics() {
  if (!model) return;
  const evidence = $("typescript-evidence");
  const bins = model.typeScript ?? [];
  evidence.hidden = bins.length === 0;
  evidence.textContent = bins.map(ts => ts.skipped
    ? `TypeScript · ${ts.bin} · skipped (${ts.skipped})`
    : `TypeScript · ${ts.bin} · ${ts.packages} packages (${ts.bunPackages} from Bun cache) · ${ts.files} files (${ts.reusedFiles} reused)`
  ).join(" | ");
  const panel = $("diagnostic-list");
  panel.replaceChildren();
  const query = $("diagnostic-search").value.trim().toLowerCase();
  // +spec=Only capture gaps and graph diagnostics count toward the tab, even when filtering remarks.
  // +link=repo://docs/view.md
  const category = $("diagnostic-category").value;
  const capture = model.snapshot.diagnostics;
  const {diagnostics, missed, analysis} = model.coverage;
  const warnings = capture.length + diagnostics;
  $("diagnostic-count").textContent = warnings;
  const counts = {diagnostic: warnings, missed, analysis, all: warnings + missed + analysis};
  for (const [key, label] of Object.entries(channelLabels)) {
    const control = $("channel-" + key);
    control.textContent = label + " (" + counts[key] + ")";
    control.className = diagnosticChannel === key ? "active" : "";
    control.setAttribute("aria-pressed", String(diagnosticChannel === key));
  }
  if (activeTab === "diagnostics") $("stats").textContent = diagnosticStats();
  const matches = (d) => !query || `${d.location?.path || ""} ${d.code} ${d.reason || ""} ${d.importFailure || ""} ${d.message}`.toLowerCase().includes(query);
  const all = diagnosticChannel === "all";
  const issues = all || diagnosticChannel === "diagnostic" ? capture.filter(matches) : [];
  for (const [channel, records] of Object.entries(graphFindings())) {
    if (!all && diagnosticChannel !== channel) continue;
    for (const d of records) {
      if ((!category || d.category === category) && matches(d)) issues.push(d);
    }
  }
  panel.append(
    make(
      "p",
      `${issues.length} matching findings. An empty list does not prove complete static analysis.`,
    ),
  );
  for (const d of issues.slice(0, 200)) {
    const item = make("div", undefined, "item");
    item.append(make("span", d.code, "badge"), make("p", d.message));
    if (d.category) {
      const evidence = [channelLabels[d.channel], d.category, d.reason, d.importFailure].filter(Boolean);
      item.append(make("p", evidence.join(" · "), "meta"));
    }
    if (d.location?.path)
      item.append(
        make(
          "p",
          `${d.location.path}:${d.location.line} · ${d.subject}${d.relation ? " · " + d.relation : ""}`,
          "meta",
        ),
      );
    if (d.outline) item.append(make("p", JSON.stringify(d.outline), "meta"));
    panel.append(item);
  }
  if (issues.length > 200)
    panel.append(
      make(
        "p",
        "Showing the first 200 findings. Refine your search to narrow the list.",
      ),
    );
}
$("layout").addEventListener("change", renderGraph);
$("level").addEventListener("change", () => model && explore($("level").value));
$("clear-scope").addEventListener("click", () => explore($("level").value));
$("show-dependencies").addEventListener("click", () => model && explore("Component"));
$("search").addEventListener("input", renderResults);
$("confidence").addEventListener("change", updateReadingMap);
$("include-supporting").addEventListener("change", updateReadingMap);
$("overview").addEventListener("click", () => {
  mode = { type: mode.type === "top10" ? "overview" : "top10" };
  renderGraph();
});
$("back-to-graph").addEventListener("click", () => {
  mode = { type: "overview" };
  renderGraph();
});
$("fit").addEventListener("click", () => cy?.fit(cy.elements(":visible"), 45));
$("reset-graph").addEventListener("click", () => {
  if (!model) return;
  $("search").value = "";
  $("confidence").value = "all";
  $("include-supporting").checked = false;
  $("layout").value = "auto";
  $("level").value = "All";
  for (const filter of document.querySelectorAll(".graph-controls details")) filter.open = false;
  setModel(model);
});
$("diagnostic-category").addEventListener("change", renderDiagnostics);
$("diagnostic-search").addEventListener("input", renderDiagnostics);
for (const channel of Object.keys(channelLabels)) {
  $("channel-" + channel).addEventListener("click", () => {
    diagnosticChannel = channel;
    renderDiagnostics();
  });
}
const tabs = [...document.querySelectorAll('[role="tab"]')];
for (const [index, tab] of tabs.entries()) {
  tab.addEventListener("click", () => activateTab(tab.id.slice(4)));
  tab.addEventListener("keydown", (event) => {
    let next;
    if (event.key === "ArrowRight") next = (index + 1) % tabs.length;
    else if (event.key === "ArrowLeft") next = (index + tabs.length - 1) % tabs.length;
    else if (event.key === "Home") next = 0;
    else if (event.key === "End") next = tabs.length - 1;
    else return;
    event.preventDefault();
    tabs[next].focus();
    activateTab(tabs[next].id.slice(4));
  });
}
$("refresh").addEventListener("click", async () => {
  $("refresh").disabled = true;
  $("refresh").textContent = "Building…";
  notice("Capturing a new snapshot. The current snapshot remains available.");
  try {
    const data = await api("/api/refresh", {
      method: "POST",
      headers: { "X-Repocli-View": "1" },
    });
    notice();
    setModel(data);
  } catch (err) {
    notice(`Refresh failed; keeping the previous snapshot. ${err.message}`);
  } finally {
    $("refresh").disabled = false;
    $("refresh").textContent = "↻ Refresh snapshot";
  }
});
for (const group of relationGroups) {
  const item = make("span"), swatch = make("i");
  item.title = group.kinds.length ? group.kinds.join(", ") : "Other relation kinds";
  swatch.style.backgroundColor = group.color;
  swatch.setAttribute("aria-hidden", "true");
  item.append(swatch, document.createTextNode(group.label));
  $("relation-legend").append(item);
}
api("/api/graph")
  .then(setModel)
  .catch((err) => notice(`Cannot load graph: ${err.message}`));
