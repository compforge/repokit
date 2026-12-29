package analysis

import (
	"testing"

	"github.com/compforge/repokit/toolkit/go/internal/codegraph"
)

// +case:id=repository_graph_capacity,desc=`Navigation and View share repository capacity`,expect=`Worker overrides leave analysis and publication limits intact`
func TestRepositoryResources(t *testing.T) {
	defaults, parallel := RepositoryResources(0), RepositoryResources(4)
	if defaults.Concurrency != 0 || parallel.Concurrency != 4 {
		t.Fatal("repository worker count lost")
	}
	if defaults.Analysis.FlowSteps <= codegraph.DefaultFlowSteps {
		t.Fatal("repository navigation must allow more flow work than local impact analysis")
	}
	if defaults.Analysis != parallel.Analysis || defaults.MaxNodes != parallel.MaxNodes ||
		defaults.MaxRelations != parallel.MaxRelations || defaults.MaxEvidence != parallel.MaxEvidence {
		t.Fatal("worker count changed repository graph limits")
	}
}
