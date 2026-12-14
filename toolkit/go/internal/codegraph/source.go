package codegraph

import (
	"strings"
	"sync"

	shared "github.com/compforge/codegraph"
)

type Symbol struct {
	QualifiedName string `json:"qualifiedName"`
	Name          string `json:"name"`
	Kind          string `json:"kind"`
	StartLine     int    `json:"startLine"`
	EndLine       int    `json:"endLine"`
}

type Source struct {
	Language    string
	Symbols     []Symbol
	Diagnostics []Diagnostic
}

var supportedLanguages sync.Map

var dependencyTags = sync.OnceValue(func() *shared.TagMatcher {
	matcher, err := shared.NewTagMatcher(nil)
	if err != nil {
		panic(err)
	}
	return matcher
})

// IsDependencyMaterial applies CodeGraph's built-in dependency classification
// to repository candidates. Git's administrative paths are outside the catalog.
// +link=repo://docs/codegraph.md
func IsDependencyMaterial(name string) bool {
	if strings.Contains("/"+name+"/", "/.git/") {
		return true
	}
	decision, _ := dependencyTags().Decision(shared.TagMaterial{Kind: shared.DocumentNodeKind, Path: name}, shared.DependencyTag)
	return decision == shared.TagYes
}

// +rule=`A registered grammar without declaration capability is not a repokit source language`
func Language(name string) string {
	language := shared.Language(name)
	if language == "" {
		return ""
	}
	if supported, ok := supportedLanguages.Load(language); ok {
		if supported.(bool) {
			return language
		}
		return ""
	}
	capabilities := shared.Capabilities(language)
	supported := len(capabilities) == 1 && len(capabilities[0].Declarations) > 0
	supportedLanguages.Store(language, supported)
	if supported {
		return language
	}
	return ""
}
