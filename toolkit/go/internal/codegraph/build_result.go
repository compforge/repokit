package codegraph

import (
	"cmp"
	"path"
	"reflect"
	"slices"
	"strings"
)

// Result attaches resolution configuration to visited nodes. Catalog resources
// themselves never trigger source parsing or discover candidates.
func (b *Builder) Result() BuildResult {
	req, resolver, visited, configIssues, link := b.req, b.resolver, b.visited, b.configIssues, b.link
	// Configuration applicability scopes diagnostics only. It must never be
	// confused with an evidenced source dependency by the impact consumer.
	activeConfigs := map[string]bool{}
	for config := range req.Files {
		if !strings.HasPrefix(path.Base(config), "tsconfig") || !strings.HasSuffix(config, ".json") || ignoredDependency(config) {
			continue
		}
		if visited[config] {
			activeConfigs[config] = true
		}
		dir := path.Dir(config)
		for name := range visited {
			lang := Language(name)
			if (lang == "typescript" || lang == "tsx" || lang == "javascript") && (dir == "." || strings.HasPrefix(name, dir+"/")) {
				activeConfigs[config] = true
				link(name, config, ConfigScope, config, 0)
			}
		}
	}
	var configQueue []string
	for config := range activeConfigs {
		configQueue = append(configQueue, config)
	}
	configQueue = unique(configQueue)
	for i := 0; i < len(configQueue); i++ {
		config := configQueue[i]
		for _, parent := range unique(resolver.configDependencies[config]) {
			// Missing parents remain diagnostics, not asserted dependency edges.
			if _, exists := resolver.configData(parent); !exists {
				continue
			}
			link(config, parent, ConfigExtends, config, 0)
			if !activeConfigs[parent] {
				activeConfigs[parent] = true
				configQueue = append(configQueue, parent)
			}
		}
	}
	var issues []Diagnostic
	for _, issue := range configIssues {
		relevant := activeConfigs[issue.Path] || visited[issue.Path]
		dir := path.Dir(issue.Path)
		for name := range visited {
			if dir == "." || strings.HasPrefix(name, dir+"/") {
				relevant = true
				break
			}
		}
		if relevant {
			// Module and manifest failures affect resolution for their directory.
			// Applicability is diagnostic context, not a dependency assertion.
			for name := range visited {
				if dir == "." || strings.HasPrefix(name, dir+"/") {
					link(name, issue.Path, ConfigScope, issue.Path, 0)
				}
			}
			issues = append(issues, issue)
		}
	}
	// Re-project onto a fresh repository overlay: extending the shared graph can
	// revise resolution diagnostics, so old source facts must not accumulate.
	result := BuildResult{Graph: b.sourceGraph, Index: NewImpactIndex(), ParsedFiles: slices.Clone(b.result.ParsedFiles),
		Diagnostics: append(slices.Clone(b.result.Diagnostics), issues...), Sources: map[string]Source{}}
	for _, node := range b.result.Index.Nodes {
		result.Index.AddNode(node)
	}
	for _, edges := range b.result.Index.incoming {
		for _, edge := range edges {
			result.Index.AddRelation(edge)
		}
	}
	sources := projectSources(b.sourceGraph, result.Index, b.enabled)
	var documents []string
	for name := range b.workset {
		documents = append(documents, name)
	}
	for _, name := range unique(documents) {
		source := sources[name]
		result.Sources[name] = source.Source
		for _, s := range source.Symbols {
			id := SymbolID(name, s.QualifiedName)
			result.Index.AddNode(Node{ID: id, Kind: "symbol", File: name, Name: s.QualifiedName, StartLine: s.StartLine, EndLine: s.EndLine})
			parent := name
			if owner := source.parents[s.QualifiedName]; owner != "" {
				parent = SymbolID(name, owner)
			}
			if b.enabled[Contains] {
				result.Index.AddRelation(Relation{From: parent, To: id, Kind: Contains, File: name, Line: s.StartLine})
			}
		}
		for _, issue := range source.Diagnostics {
			if issue.Kind == "" || b.enabled[issue.Kind] {
				result.Diagnostics = append(result.Diagnostics, issue)
			}
		}
	}
	slices.SortFunc(result.Diagnostics, func(a, b Diagnostic) int {
		if c := cmp.Compare(a.Path, b.Path); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Line, b.Line); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Code, b.Code); c != 0 {
			return c
		}
		return cmp.Compare(a.Message, b.Message)
	})
	// Early extraction and the final shared report can contain the same gap.
	// Compare its structured value, including outline counters, once per build.
	result.Diagnostics = slices.CompactFunc(result.Diagnostics, func(a, b Diagnostic) bool { return reflect.DeepEqual(a, b) })
	result.ParsedFiles = unique(result.ParsedFiles)
	return result
}
