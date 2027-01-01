package project

import (
	"path"
	"slices"
	"strings"

	shared "github.com/compforge/codegraph"
)

// GraphComponents projects only ownership and manifest paths into CodeGraph.
// Identity, product membership, tools and installation paths stay in RepoKit.
// +link=repo://docs/codegraph.md
func (r Repository) GraphComponents() []shared.Component {
	out := make([]shared.Component, 0, len(r.Components))
	for _, component := range r.Components {
		out = append(out, shared.Component{Root: component.Root, Manifests: component.Manifests})
	}
	return out
}

// ComponentLayout discovers ownership from snapshot paths without loading tooling metadata.
func ComponentLayout(files map[string][]byte) Repository {
	return Repository{Components: discover(files)}
}

// SourceComponents discovers ownership from admitted documents without
// inspecting tooling or installation metadata during graph budget retries.
func SourceComponents(docs []shared.Document) []shared.Component {
	files := make(map[string][]byte, len(docs))
	for _, doc := range docs {
		files[doc.Path] = doc.Content
	}
	return ComponentLayout(files).GraphComponents()
}

// TypeScriptDeclarationsPath is the snapshot's optional CodeGraph declaration summary.
const TypeScriptDeclarationsPath = ".codegraph/typescript.json"

// IsGraphConfig includes the exact configuration names understood by the graph.
// Other tsconfig variants can still be useful for source role reporting.
func IsGraphConfig(name string) bool {
	return name == TypeScriptDeclarationsPath || path.Base(name) == "tsconfig.json" || ManifestEcosystem(name) != ""
}

// IsSourceMaterial recognizes code and graph configuration without review admission policy.
func IsSourceMaterial(name string) bool {
	tags := materialTags.DocumentTags(shared.Document{Path: name})
	return IsGraphConfig(name) || slices.Contains(tags, shared.SourceTag) || slices.Contains(tags, shared.ManifestTag)
}

// SourceRoles combines path conventions and graph facts. Framework/naming roles
// are hints, not proof of framework binding; Go runtime entrypoints use only
// CodeGraph Entrypoint facts. Consumers own review and execution policy.
func SourceRoles(name string, g *shared.Graph) []string {
	var roles []string
	tags := materialTags.DocumentTags(shared.Document{Path: name})
	switch {
	case ManifestEcosystem(name) != "" || slices.Contains(tags, shared.ManifestTag):
		roles = append(roles, "manifest")
	case slices.Contains(tags, shared.LockfileTag):
		roles = append(roles, "lock")
	case slices.Contains(tags, shared.SourceTag):
		roles = append(roles, "source")
	}
	base := path.Base(name)
	if (base == "tsconfig.json" || strings.HasPrefix(base, "tsconfig.")) && strings.HasSuffix(base, ".json") {
		roles = append(roles, "manifest")
	}
	if !slices.Contains(roles, "source") {
		return roles
	}
	if IsTestFile(name) || base == "conftest.py" {
		roles = append(roles, "test")
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".py":
		if base == "__main__.py" {
			roles = append(roles, "entrypoint")
		}
	case ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs":
		if strings.TrimSuffix(base, path.Ext(base)) == "main" {
			roles = append(roles, "entrypoint")
		}
	}

	if g == nil {
		return roles
	}
	for _, n := range g.Nodes() {
		if n.Location == nil || n.Location.Path != name {
			continue
		}
		if n.Entrypoint && !slices.Contains(roles, "entrypoint") {
			roles = append(roles, "entrypoint")
		}
		if n.Language != "python" {
			continue
		}
		if n.ReferenceKind == shared.DecoratorReference && len(g.RelationsFrom(n.ID, shared.Decorates)) > 0 {
			name := n.Name
			if n.Receiver != "" {
				name = n.Receiver + "." + name
			}
			parts := strings.Split(strings.ToLower(name), ".")
			if len(parts) < 2 {
				continue
			}
			switch parts[len(parts)-1] {
			case "get", "post", "put", "patch", "delete", "options", "head", "trace", "api_route", "websocket", "websocket_route":
				if !slices.Contains(roles, "handler") {
					roles = append(roles, "handler")
				}
			}
		}
		if base == "main.py" && n.ReferenceKind == shared.CallReference && n.Name == "FastAPI" && !slices.Contains(roles, "entrypoint") {
			roles = append(roles, "entrypoint")
		}
	}
	return roles
}

// IsTestFile supplies the shared repository naming convention used by role and
// impact consumers. conftest.py supplies test support roles but is not a runnable
// test candidate. Naming does not prove execution or production ownership.
func IsTestFile(name string) bool {
	return slices.Contains(materialTags.DocumentTags(shared.Document{Path: name}), shared.TestTag)
}
