"use strict";

// +spec=`Reading rank counts distinct semantic neighbors, not reference occurrences or ownership edges`
// +why=`Centrality provides an explainable reading order, not a claim of business importance`
function buildReadingMap(allNodes, relations, selectedKinds, acceptRelation, includeSupporting = false, aggregate = true) {
  const byID = new Map(allNodes.map((n) => [n.id, n]));
  const documentTags = new Map(allNodes.filter((n) => n.kind === "Document").map((n) => [n.location?.path, n.tags || []]));
  function excluded(n) {
    if (includeSupporting || n?.kind === "Component") return false;
    const path = n?.location?.path || n?.path || "";
    return /_test\.go$|(^|\/)(tests?|__tests__)\//.test(path) ||
      (documentTags.get(path) || []).some((tag) => ["dependency", "generated", "test_fixture", "build_output"].includes(tag));
  }
  const selected = new Map(allNodes.filter((n) => selectedKinds.has(n.kind) && !excluded(n)).map((n) => [n.id, n]));
  const documents = new Map(allNodes.filter((n) => n.kind === "Document").map((n) => [n.location?.path, n.id]));
  const parents = new Map();
  // Semantic membership wins over lexical enclosure, including Go receivers.
  for (const kind of ["encloses", "contains", "occurs_in"]) {
    for (const r of relations) {
      if (r.kind !== kind) continue;
      if (kind === "occurs_in") parents.set(r.source, r.target);
      else parents.set(r.target, r.source);
    }
  }
  const owners = new Map();
  function owner(id) {
    if (owners.has(id)) return owners.get(id);
    let current = id;
    const seen = new Set();
    while (!selected.has(current) && parents.has(current) && !seen.has(current)) {
      seen.add(current);
      current = parents.get(current);
    }
    const doc = documents.get(byID.get(id)?.location?.path);
    const result = selected.has(current) ? current : selected.has(doc) ? doc : undefined;
    owners.set(id, result);
    return result;
  }
  const metrics = new Map([...selected.keys()].map((id) => [id, {
    neighbors: new Set(), incoming: new Set(), outgoing: new Set(),
  }]));
  const groups = new Map();
  const semantic = new Set(["depends_on", "source", "manifest", "build", "overrides", "calls", "reads", "writes", "uses_type", "captures", "uses_resource", "extends", "implements", "aliases", "imports", "exports", "decorates"]);
  for (const r of relations) {
    if (!acceptRelation(r) || excluded(byID.get(r.source)) || excluded(byID.get(r.target))) continue;
    const source = aggregate ? owner(r.source) : r.source;
    const target = aggregate ? owner(r.target) : r.target;
    if (!selected.has(source) || !selected.has(target)) continue;
    if (!source || !target || source === target) continue;
    if (semantic.has(r.kind)) {
      metrics.get(source).neighbors.add(target);
      metrics.get(target).neighbors.add(source);
      metrics.get(source).outgoing.add(target);
      metrics.get(target).incoming.add(source);
    }
    const key = JSON.stringify([source, target, r.kind]);
    if (!groups.has(key)) groups.set(key, { id: `reading-link-${groups.size}`, source, target, kind: r.kind, evidence: [] });
    groups.get(key).evidence.push(r);
  }
  const ranked = [...selected.values()].sort((a, b) =>
    metrics.get(b.id).neighbors.size - metrics.get(a.id).neighbors.size ||
    `${a.location?.path || a.path}:${a.name}`.localeCompare(`${b.location?.path || b.path}:${b.name}`));
  return { ranked, metrics, links: [...groups.values()] };
}

// +spec=Degree uses the ranked candidate graph before display limits or thresholding.
// +why=Hiding a hub's neighbors must not lower the hub's own degree.
function degreeStops({ ranked, metrics }) {
  const stops = [{ degree: 0, count: ranked.length }];
  const highest = ranked.length ? metrics.get(ranked[0].id).neighbors.size : 0;
  // Walk equal-degree runs from low to high. Keep fine steps near zero and
  // space larger thresholds geometrically, always including the highest rank.
  for (let i = ranked.length - 1; i >= 0; i--) {
    const degree = metrics.get(ranked[i].id).neighbors.size;
    if (!degree || degree === stops.at(-1).degree) continue;
    if (degree <= 8 || degree >= stops.at(-1).degree * 1.4 || degree === highest)
      stops.push({ degree, count: i + 1 });
  }
  return stops;
}

// A component may have no admitted documents or directory node.
function componentGraph(components, snapshot) {
  const dirs = new Map(snapshot.nodes.map(n => [n.path, n]));
  const roots = components.map(c => ({
    id: dirs.get(c.root)?.id || "component:" + c.root,
    kind: "Component", path: c.root, name: c.root,
  }));
  const ids = new Map(roots.map(n => [n.path, n.id]));
  const links = [];
  for (const dep of snapshot.componentDependencies || []) {
    for (const proof of dep.evidence) {
      links.push({
        source: ids.get(dep.source), target: ids.get(dep.target), kind: dep.kind,
        location: {path: proof.path}, targetPath: proof.targetPath,
        declaration: proof.declaration, sourceRelationIds: proof.sourceRelationIds,
        confidence: proof.confidence || "exact",
      });
    }
  }
  return {nodes: roots, relations: links};
}

function ownerOf(components, path) {
  return components.reduce((owner, component) => {
    const root = component.root;
    const contains = root === "." || path === root || path.startsWith(root + "/");
    return contains && (!owner || owner.root === "." || root.length > owner.root.length)
      ? component : owner;
  }, undefined);
}
