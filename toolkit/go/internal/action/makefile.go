package action

import (
	"fmt"
	"slices"
	"strings"

	"github.com/compforge/repokit/toolkit/go/internal/makefile"
)

// +spec=Format selects the first declared target in format, fmt, fix order; execution failure never selects another alias.
// +link=component://docs/validation.md
func MakeTarget(contract makefile.Contract, check string) string {
	var candidates []string
	switch check {
	case "depot":
		candidates = []string{"depot"}
	case "format":
		candidates = []string{"format", "fmt", "fix"}
	case "lint":
		candidates = []string{"lint-ci", "lint"}
	case "test":
		candidates = []string{"test", "test-ci", "test-local"}
	case "build":
		candidates = []string{"build"}
	}
	for _, target := range candidates {
		if contract.Targets[target] {
			return target
		}
	}
	return ""
}

// MakeCommand clears sibling selectors so inherited file lists cannot narrow an unrelated action.
func MakeCommand(contract makefile.Contract, target, variable string, spec CheckSpec, workers int) []string {
	command := []string{"make", "-f", "Makefile", target}
	variables := []string{"LINT_FILES", "TEST_FILES"}
	if !slices.Contains(variables, variable) && contract.Variables[variable] {
		variables = append(variables, variable)
	}
	for _, name := range variables {
		value := ""
		if name == variable {
			value = strings.Join(spec.Files, " ")
		}
		command = append(command, name+"="+value)
	}
	if spec.Symbols != nil {
		command = append(command, "TEST_SYMBOLS="+strings.Join(spec.Symbols, " "))
	}
	if workers > 0 {
		command = append(command, fmt.Sprintf("%s_WORKERS=%d", strings.ToUpper(spec.Check), workers))
	}
	return command
}
