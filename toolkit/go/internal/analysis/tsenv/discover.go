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

// A TypeScriptProject has one virtual /node_modules. Only components
// sharing the same Depot bin can safely contribute to that environment.
type plan struct {
	bin          string
	multiple     bool
	local, roots map[string]bool
	names        []string
}

func discover(layout project.Repository, files map[string][]byte) plan {
	p := plan{local: map[string]bool{}, roots: map[string]bool{}}
	explicit := false
	deps := map[string]bool{}
	for _, component := range layout.Components {
		file := path.Join(component.Root, "package.json")
		if !slices.Contains(component.Manifests, file) {
			continue
		}
		var m manifest
		if json.Unmarshal(files[file], &m) != nil {
			continue
		}
		p.local[m.Name] = true
		if component.Depot == nil {
			continue
		}
		for _, bin := range component.Depot.Bins {
			if path.Base(bin.Path) != "node_modules" {
				continue
			}
			if p.bin != "" && p.bin != bin.Path {
				return plan{multiple: true}
			}
			p.bin = bin.Path
			for _, group := range m.Groups() {
				for name, spec := range group {
					if !strings.HasPrefix(spec, "workspace:") {
						deps[name] = true
					}
				}
			}
			var config struct{ CompilerOptions struct{ Types []string } }
			data := files[path.Join(component.Root, "tsconfig.json")]
			if json.Unmarshal(pretty.Spec(data), &config) == nil && config.CompilerOptions.Types != nil {
				explicit = true
				for _, name := range config.CompilerOptions.Types {
					p.roots[name] = true
					p.roots["@types/"+strings.ReplaceAll(strings.TrimPrefix(name, "@"), "/", "__")] = true
				}
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(deps)) {
		if p.local[name] || !packageName.MatchString(name) {
			continue
		}
		if !explicit && strings.HasPrefix(name, "@types/") {
			p.roots[name] = true
		}
		p.names = append(p.names, name)
	}
	return p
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
