package codegraph

import (
	"encoding/json"
	"path"
	"sort"
	"strings"
)

// Explore unsupported or ambiguous entries only after native resolution misses.
// The captured package name comes from the graph. No candidate establishes a binding.
func (r *resolver) workspaceCandidates(root, spec, pkg string) []string {
	var m struct {
		Exports      json.RawMessage
		Main, Module string
	}
	if json.Unmarshal(r.files[path.Join(root, "package.json")], &m) != nil {
		return nil
	}
	key := "."
	if spec != pkg {
		key = "./" + strings.TrimPrefix(spec, pkg+"/")
	}
	var targets []string
	if len(m.Exports) > 0 {
		value := m.Exports
		var entries map[string]json.RawMessage
		if json.Unmarshal(value, &entries) == nil {
			subpaths := false
			for k := range entries {
				if strings.HasPrefix(k, ".") {
					subpaths = true
				}
			}
			if subpaths {
				var ok bool
				value, ok = entries[key]
				if !ok {
					return nil
				}
			} else if key != "." {
				return nil
			}
		} else if key != "." {
			return nil
		}
		var collect func(json.RawMessage) bool
		collect = func(raw json.RawMessage) bool {
			var target string
			if json.Unmarshal(raw, &target) == nil {
				if target == "" {
					return false
				}
				targets = append(targets, target)
				return true
			}
			var conditions map[string]json.RawMessage
			if json.Unmarshal(raw, &conditions) != nil || len(conditions) == 0 {
				return false
			}
			var keys []string
			for k := range conditions {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				if strings.HasPrefix(k, ".") || !collect(conditions[k]) {
					return false
				}
			}
			return true
		}
		if !collect(value) {
			return nil
		}
	} else if key == "." {
		if m.Main != "" {
			targets = append(targets, m.Main)
		}
		if m.Module != "" {
			targets = append(targets, m.Module)
		}
		if len(targets) == 0 {
			targets = []string{"./index"}
		}
	} else {
		targets = []string{key}
	}
	targets = unique(targets)
	var found []string

	for _, target := range targets {
		if path.IsAbs(target) || strings.Contains(target, "*") {
			continue
		}
		name := path.Join(root, target)
		if name == ".." || strings.HasPrefix(name, "../") || (root != "." && !strings.HasPrefix(name, root+"/")) {
			continue
		}
		resolved, issue := r.relativeImport(name)
		if issue != nil {
			resolved = issue.Targets
		}
		found = append(found, resolved...)
	}
	return found
}
