// Command focusedtest runs selected Go tests in their owning packages.
package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

func testName(name string) bool {
	suffix, ok := strings.CutPrefix(name, "Test")
	first, _ := utf8.DecodeRuneInString(suffix)
	return ok && name != "TestMain" && !unicode.IsLower(first)
}

// +spec=Only named functions narrow a package. Unknown declarations or shared setup retain the complete package.
// +link=repo://docs/validation.md#测试选择与耗时
func testFilter(files []string, hints map[string][]string) string {
	var names, helpers []string
	for _, file := range files {
		if !strings.HasSuffix(file, "_test.go") || len(hints) > 0 && len(hints[file]) == 0 {
			return ""
		}
		source, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
		if err != nil {
			return ""
		}
		selected := make(map[string]bool)
		for _, name := range hints[file] {
			selected[name] = true
		}
		before := len(names)
		for _, decl := range source.Decls {
			if group, ok := decl.(*ast.GenDecl); ok && group.Tok == token.IMPORT {
				continue
			}
			fn, ok := decl.(*ast.FuncDecl)
			if len(hints) > 0 && (!ok || !selected[fn.Name.Name]) {
				continue
			}
			if !ok || fn.Recv != nil {
				return ""
			}
			name := fn.Name.Name
			delete(selected, name)
			switch {
			case testName(name):
				names = append(names, name)
			case len(hints) == 0, name == "TestMain", name == "init":
				return ""
			default:
				helpers = append(helpers, name)
			}
		}
		if len(selected) > 0 || len(hints) == 0 && len(names) == before {
			return ""
		}
	}
	if len(helpers) > 0 {
		users := helperUsers(filepath.Dir(files[0]), helpers)
		if len(users) == 0 {
			return ""
		}
		names = append(names, users...)
	}
	slices.Sort(names)
	return "^(" + strings.Join(slices.Compact(names), "|") + ")$"
}

// Inspect siblings only for shared helpers. Include references passed as callbacks
// and walk callers through other helpers. Ambiguous uses widen the package.
func helperUsers(dir string, helpers []string) []string {
	files, err := filepath.Glob(filepath.Join(dir, "*_test.go"))
	if err != nil {
		return nil
	}
	users := make(map[string][]string)
	for _, file := range files {
		source, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
		if err != nil {
			return nil
		}
		for _, decl := range source.Decls {
			var caller string
			var node ast.Node = decl
			if fn, ok := decl.(*ast.FuncDecl); ok {
				if fn.Body == nil {
					continue
				}
				node = fn.Body
				if fn.Recv == nil {
					caller = fn.Name.Name
				}
			}
			ast.Inspect(node, func(n ast.Node) bool {
				if id, ok := n.(*ast.Ident); ok {
					users[id.Name] = append(users[id.Name], caller)
				}
				return true
			})
		}
	}
	var names []string
	seen := make(map[string]bool)
	for len(helpers) > 0 {
		helper := helpers[0]
		helpers = helpers[1:]
		if seen[helper] {
			continue
		}
		seen[helper] = true
		if len(users[helper]) == 0 {
			return nil
		}
		for _, caller := range users[helper] {
			switch {
			case caller == "", caller == "TestMain", caller == "init":
				return nil
			case testName(caller):
				names = append(names, caller)
			default:
				helpers = append(helpers, caller)
			}
		}
	}
	return names
}

func main() {
	hints := make(map[string][]string)
	for _, hint := range strings.Fields(os.Getenv("FOCUSED_GO_SYMBOLS")) {
		if i := strings.LastIndexByte(hint, ':'); i >= 0 {
			hints[hint[:i]] = append(hints[hint[:i]], hint[i+1:])
		}
	}
	packages := make(map[string][]string)
	for _, file := range strings.Fields(os.Getenv("FOCUSED_GO_FILES")) {
		dir := filepath.Dir(file)
		packages[dir] = append(packages[dir], file)
	}
	failed := false
	for _, dir := range slices.Sorted(maps.Keys(packages)) {
		args := []string{"test", "-json"}
		if filter := testFilter(packages[dir], hints); filter != "" {
			args = append(args, "-run", filter)
		}
		args = append(args, "./"+dir)
		cmd := exec.Command("go", args...)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			failed = true
		}
	}
	if failed {
		os.Exit(1)
	}
}
