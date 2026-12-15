package impact

import (
	"reflect"
	"testing"
)

func TestGoDeclarationChangeKeepsPackageImpact(t *testing.T) {
	for _, tc := range []struct{ source, old, new, symbol string }{
		{"package core\ntype Value int\n", "int", "string", "Value"},
		{"package core\ntype Value = int\n", "int", "string", "Value"},
		{"package core\nconst Value = 1\n", "1", "2", "Value"},
		{"package core\nvar Value = 1\n", "1", "2", "Value"},
	} {
		t.Run(tc.source, func(t *testing.T) {
			r := runChange(t, map[string]string{
				"go.mod":               "module example.com/sample\n\ngo 1.25.0\n",
				"core/value.go":        tc.source,
				"tests/core_test.go":   "package tests\nimport _ \"example.com/sample/core\"\n",
				"tests/helper_test.go": "package tests\nfunc helper() {}\n",
			}, "core/value.go", tc.old, tc.new)
			if r.Scope != "focused" || !reflect.DeepEqual(r.TestFiles, []string{"tests/core_test.go", "tests/helper_test.go"}) {
				t.Fatalf("result: %+v", r)
			}
			change := r.Changes[0]
			if len(change.Before) != 1 || len(change.After) != 1 || change.Before[0].Name != tc.symbol || change.After[0].Name != tc.symbol {
				t.Fatalf("declarations missing: %+v", change)
			}
		})
	}
}

func TestPythonAssignmentChangeUsesSymbolSeed(t *testing.T) {
	r := runChange(t, map[string]string{
		"src/values.py":       "VALUE = 1\nOTHER = 2\n",
		"tests/test_value.py": "from ..src.values import VALUE\n",
		"tests/test_other.py": "from ..src.values import OTHER\n",
	}, "src/values.py", "VALUE = 1", "VALUE = 3")
	if r.Scope != "focused" || !reflect.DeepEqual(r.TestFiles, []string{"tests/test_value.py"}) {
		t.Fatalf("assignment lost symbol impact: %+v", r)
	}
	change := r.Changes[0]
	if len(change.Before) != 1 || len(change.After) != 1 || change.Before[0].Name != "VALUE" || change.After[0].Name != "VALUE" {
		t.Fatalf("assignment declaration missing: %+v", change)
	}
}

func TestUncoveredExpressionUsesFileSeed(t *testing.T) {
	r := runChange(t, map[string]string{
		"src/values.py":       "VALUE = 1\nOTHER = 2\nVALUE + OTHER\n",
		"tests/test_value.py": "from ..src.values import VALUE\n",
		"tests/test_other.py": "from ..src.values import OTHER\n",
	}, "src/values.py", "VALUE + OTHER", "VALUE - OTHER")
	if !reflect.DeepEqual(r.TestFiles, []string{"tests/test_other.py", "tests/test_value.py"}) {
		t.Fatalf("uncovered expression lost file impact: %+v", r)
	}
	if len(r.Changes[0].After) != 0 {
		t.Fatalf("invented expression declaration: %+v", r.Changes[0])
	}
}

// +case=A test calling the changed function is recommended even when its shortest impact route is an import.
func TestDirectTestSelection(t *testing.T) {
	result := runChange(t, map[string]string{
		"src/value.ts":        "export function value() {return 1;}\nexport function other(){return 0;}\n",
		"tests/value.test.ts": "import {value} from '../src/value';\nexport function testValue(){return value();}\n",
		"tests/other.test.ts": "import {value, other} from '../src/value';\nexport function testOther(){return other();}\n",
	}, "src/value.ts", "return 1", "return 2")
	if !reflect.DeepEqual(result.TestSelection.Files, []string{"tests/value.test.ts"}) || len(result.TestSelection.UnmatchedSources) != 0 {
		t.Fatalf("selection: %+v", result.TestSelection)
	}
}

// +case=Changes to typed members and function values select direct tests, excluding unrelated members with the same names in a test importing the same module.
func TestTypeScriptDirectTestSelection(t *testing.T) {
	const control = "import * as api from '../src/lib'; class Other {value=0;save(){}} function check(v:Other){v.save();return v.value}"
	for _, tc := range []struct{ name, source, old, replacement, consumer string }{
		{"loop-method", "export class Row {\n save() { return 1 }\n}\n", "return 1", "return 2", "import {Row} from '../src/lib';\nfunction check(rows: Row[]){for(const r of rows) r.save()}"},
		{"ctrl-method", "export class Row {\n save() { return 1 }\n}\n", "return 1", "return 2", "import {Row} from '../src/lib';\nfunction check(r: Row){r.save()}"},
		{"field", "export class Row {\n value = 1\n}\n", "value = 1", "value = 2", "import {Row} from '../src/lib';\nfunction check(r: Row){return r.value}"},
		{"property", "export interface Row {\n value: string\n}\n", "value: string", "value: number", "import {Row} from '../src/lib';\nfunction check(r: Row){return r.value}"},
		{"callback", "export function run(){ return 1 }", "return 1", "return 2", "import {run} from '../src/lib';\ntest('run',()=>{run()})"},
		{"ctrl-call", "export function run(){ return 1 }", "return 1", "return 2", "import {run} from '../src/lib';\nfunction check(){run()}"},
		{"arrow", "export const run=()=>1\n", "()=>1", "()=>2", "import {run} from '../src/lib';\ntest('run',()=>{run()})"},
		{"shorthand", "export interface Row {\n value: string\n}\n", "value: string", "value: number", "import {Row} from '../src/lib';\nfunction check(r:Row){const {value}=r;return value}"},
		{"renamed", "export interface Row {\n value: string\n}\n", "value: string", "value: number", "import {Row} from '../src/lib';\nfunction check(r:Row){const {value:v}=r;return v}"},
		{"callback-method", "export class Row {\n save(){return 1}\n}\n", "return 1", "return 2", "import {Row} from '../src/lib';\nfunction check(rows: Row[]){rows.forEach(r=>r.save())}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := runChange(t, map[string]string{"src/lib.ts": tc.source, "tests/control.test.ts": control, "tests/lib.test.ts": tc.consumer + "\n"}, "src/lib.ts", tc.old, tc.replacement)
			if !reflect.DeepEqual(r.TestSelection.Files, []string{"tests/lib.test.ts"}) || len(r.TestSelection.UnmatchedSources) != 0 {
				t.Fatalf("selection: %+v", r.TestSelection)
			}
		})
	}
}
