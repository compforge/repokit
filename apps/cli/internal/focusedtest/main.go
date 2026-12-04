// Command focusedtest runs the CLI Makefile's selected Go tests in their owning packages.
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

// A selected helper, fixture or TestMain can affect tests in other files.
// In that case omit -run for the entire owning package.
func testFilter(files []string) string {
	var names []string
	for _, path := range files {
		if !strings.HasSuffix(path, "_test.go") {
			return ""
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			return ""
		}
		before := len(names)
		for _, decl := range file.Decls {
			if group, ok := decl.(*ast.GenDecl); ok && group.Tok == token.IMPORT {
				continue
			}
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || !testName(fn.Name.Name) {
				return ""
			}
			names = append(names, fn.Name.Name)
		}
		if len(names) == before {
			return ""
		}
	}
	return "^(" + strings.Join(names, "|") + ")$"
}

func testName(name string) bool {
	suffix, ok := strings.CutPrefix(name, "Test")
	first, _ := utf8.DecodeRuneInString(suffix)
	return ok && name != "TestMain" && !unicode.IsLower(first)
}

func main() {
	packages := make(map[string][]string)
	for _, file := range strings.Fields(os.Getenv("FOCUSED_GO_FILES")) {
		dir := filepath.Dir(file)
		packages[dir] = append(packages[dir], file)
	}
	failed := false
	for _, dir := range slices.Sorted(maps.Keys(packages)) {
		args := []string{"test", "-json"}
		if filter := testFilter(packages[dir]); filter != "" {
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
