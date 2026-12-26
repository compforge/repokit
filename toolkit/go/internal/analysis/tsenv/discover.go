// Package tsenv prepares local dependency inputs for working-tree views.
package tsenv

import (
	"encoding/json"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/compforge/repokit/toolkit/go/internal/project"
	"github.com/tidwall/pretty"
)

type manifest struct {
	project.NodeDependencies
	Name, Version, Types, Typings string
}

var packageName = regexp.MustCompile("^(?:@[a-zA-Z0-9_-][a-zA-Z0-9_.-]*/)?[a-zA-Z0-9_-][a-zA-Z0-9_.-]*$")
var version = regexp.MustCompile("^[0-9]+[.][0-9]+[.][0-9]+(?:[-+][a-zA-Z0-9.+-]+)?$")

// A Depot bin supplies one set of package versions. Each component still
// selects its own ambient entries with compilerOptions.types.
type plan struct {
	bin                string
	local, deps, roots map[string]bool
	components         map[string]map[string]bool
	names              []string
}

func discover(repo project.Repository, files map[string][]byte) []*plan {
	bins := map[string]*plan{}
	packages := map[string]*plan{}
	local := map[string]bool{}
	for _, component := range repo.Components {
		file := path.Join(component.Root, "package.json")
		if !slices.Contains(component.Manifests, file) {
			continue
		}
		var m manifest
		if json.Unmarshal(files[file], &m) != nil {
			continue
		}
		local[m.Name] = true
		if component.Depot == nil {
			continue
		}
		for _, bin := range component.Depot.Bins {
			if path.Base(bin.Path) != "node_modules" {
				continue
			}
			p := bins[bin.Path]
			if p == nil {
				p = &plan{bin: bin.Path, deps: map[string]bool{}, roots: map[string]bool{}, components: map[string]map[string]bool{}}
				bins[bin.Path] = p
			}
			for _, group := range m.Groups() {
				for name, spec := range group {
					if !strings.HasPrefix(spec, "workspace:") {
						p.deps[name] = true
					}
				}
			}
			packages[component.Root] = p
		}
	}
	// A Makefile creates an ownership boundary, but only a package.json
	// changes which Node installation is visible to scripts in that subtree.
	for _, component := range repo.Components {
		var config []byte
		for dir := component.Root; ; dir = path.Dir(dir) {
			if config == nil {
				config = files[path.Join(dir, "tsconfig.json")]
			}
			if _, ok := files[path.Join(dir, "package.json")]; ok {
				if p := packages[dir]; p != nil {
					p.components[component.Root] = ambientTypes(config)
				}
				break
			}
			if dir == "." {
				break
			}
		}
	}
	var plans []*plan
	for _, bin := range slices.Sorted(maps.Keys(bins)) {
		p := bins[bin]
		p.local = maps.Clone(local)
		for _, name := range slices.Sorted(maps.Keys(p.deps)) {
			if local[name] || !packageName.MatchString(name) {
				continue
			}
			p.names = append(p.names, name)
			for _, types := range p.components {
				if ambient(name, types) {
					p.roots[name] = true
					break
				}
			}
		}
		if len(p.names) > 0 {
			plans = append(plans, p)
		}
	}
	return plans
}

func ambient(name string, types map[string]bool) bool {
	if types == nil {
		return strings.HasPrefix(name, "@types/")
	}
	return types[name]
}

func ambientTypes(data []byte) map[string]bool {
	var config struct{ CompilerOptions struct{ Types []string } }
	if json.Unmarshal(pretty.Spec(data), &config) != nil || config.CompilerOptions.Types == nil {
		return nil
	}
	types := map[string]bool{}
	for _, name := range config.CompilerOptions.Types {
		types[name] = true
		types["@types/"+strings.ReplaceAll(strings.TrimPrefix(name, "@"), "/", "__")] = true
	}
	return types
}

type bunLock struct{ Packages map[string][]json.RawMessage }

func (l bunLock) pin(name string) string {
	entry := l.Packages[name]
	var id string
	if len(entry) == 0 || json.Unmarshal(entry[0], &id) != nil {
		return ""
	}
	v, ok := strings.CutPrefix(id, name+"@")
	if !ok || !version.MatchString(v) {
		return ""
	}
	return v
}

func bunCache() (*os.Root, error) {
	dir := os.Getenv("BUN_INSTALL_CACHE_DIR")
	if dir == "" {
		base := os.Getenv("BUN_INSTALL")
		if base == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return nil, err
			}
			base = filepath.Join(home, ".bun")
		}
		dir = filepath.Join(base, "install", "cache")
	}
	return os.OpenRoot(dir)
}

type locations struct {
	installed, bun *os.Root
	lock           bunLock
}

func (l locations) find(name string) (*os.Root, string) {
	if l.installed != nil {
		if pkg, err := l.installed.OpenRoot(filepath.FromSlash(name)); err == nil {
			return pkg, ""
		}
	}
	if l.bun != nil {
		if pin := l.lock.pin(name); pin != "" {
			for _, suffix := range []string{"@@@1", "@@registry.npmjs.org@@@1"} {
				if pkg, err := l.bun.OpenRoot(filepath.FromSlash(name + "@" + pin + suffix)); err == nil {
					return pkg, pin
				}
			}
		}
	}
	return nil, ""
}
