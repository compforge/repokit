package analysis

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"unicode/utf8"

	shared "github.com/compforge/codegraph"
	cganalysis "github.com/compforge/codegraph/pkg/analysis"
	"github.com/compforge/repokit/toolkit/go/internal/git"
	"github.com/compforge/repokit/toolkit/go/internal/project"
)

// CallInput owns the catalog and the immutable bytes requested by one query.
// +link=repo://docs/codegraph.md
type CallInput struct {
	*SourceTree
	catalog *git.SourceCatalog
	paths   map[string][]byte
	report  SnapshotReport
}

func OpenCallInput(ctx context.Context, req InputRequest) (*CallInput, error) {
	repo, input, head, err := selectInput(ctx, req)
	if err != nil {
		return nil, err
	}
	catalog, err := repo.OpenSources(ctx, head, req.Staged)
	if err != nil {
		return nil, err
	}
	paths := make(map[string][]byte, catalog.Len())
	files := make([]SourceFile, 0, catalog.Len())
	for path, size := range catalog.Files {
		paths[path] = nil
		files = append(files, SourceFile{Path: path, Size: size})
	}
	tree, err := NewSourceTree(files)
	if err != nil {
		catalog.Close()
		return nil, err
	}
	return &CallInput{SourceTree: tree, catalog: catalog, paths: paths, report: SnapshotReport{
		SchemaVersion: 2, Checkout: repo.Root, Input: input, Head: head, Snapshot: catalog.ID(), FileCount: len(files), Diagnostics: []Diagnostic{},
	}}, nil
}

func (s *CallInput) Close() error       { return s.catalog.Close() }
func (s *CallInput) SnapshotID() string { return s.catalog.ID() }
func (s *CallInput) ReadSource(ctx context.Context, name string) (string, error) {
	data, err := s.catalog.Read(ctx, name)
	return string(data), err
}
func (s *CallInput) ReadDocument(ctx context.Context, name string) (shared.Document, error) {
	data, err := s.catalog.Read(ctx, name)
	return shared.Document{Path: name, Content: data}, err
}

func (s *CallInput) Report(err error) SnapshotReport {
	r := s.report
	if errors.Is(err, git.ErrSnapshotChanged) {
		r.Diagnostics = append(r.Diagnostics, Diagnostic{Code: "snapshot_changed", Message: err.Error()})
	}
	r.ReadCount, r.ReadBytes = s.catalog.Stats()
	return r
}

// +spec=Only a verified request can publish a successful caller or callee result.
func (s *CallInput) Verify(ctx context.Context) error {
	if err := s.catalog.Verify(ctx); err != nil {
		return err
	}
	s.report.Complete = true
	return nil
}

// Session resolves ownership and admission from the catalog. Ignore rules and
// an optional declaration summary are the only eager reads before the root.
func (s *CallInput) Session(ctx context.Context, roots []string, path string) (*shared.Session, []shared.Diagnostic, error) {
	if _, ok := s.paths[path]; !ok {
		return nil, nil, fmt.Errorf("file %q unavailable in selected snapshot", path)
	}
	scope, err := navigationScope(s.paths, roots, path)
	if err != nil {
		return nil, nil, err
	}
	opts := navigationOptions(len(s.paths))
	opts.CodeGraph.Admission.ExcludedTags = append(opts.CodeGraph.Admission.ExcludedTags, shared.BinaryTag)
	opts.CodeGraph.TagRules = append(shared.BuiltinTagRules(), shared.TagRule{
		Name: shared.BinaryTag, Pattern: ".*", Kind: shared.DocumentNodeKind,
		Observe: func(m shared.TagMaterial) []shared.TagEvidence {
			if bytes.IndexByte(m.Content, 0) >= 0 || !utf8.Valid(m.Content) {
				return []shared.TagEvidence{{Signal: shared.Confirm}}
			}
			return nil
		},
	})
	matcher, err := shared.NewTagMatcher(opts.CodeGraph.TagRules)
	if err != nil {
		return nil, nil, err
	}
	files, _, err := selectGraphMaterials(ctx, s, matcher, scope.restrict(opts))
	if err != nil {
		return nil, nil, err
	}
	paths := make([]string, 0, len(files))
	admitted := make(map[string][]byte, len(files))
	var diagnostics []shared.Diagnostic
	for _, file := range files {
		if file.Size > opts.CodeGraph.MaxDocumentBytes {
			diagnostics = append(diagnostics, shared.Diagnostic{Code: "document_byte_limit", Subject: shared.DocumentSubject, Location: shared.Location{Path: file.Path}, Message: file.Path + ": source exceeds document byte limit"})
			continue
		}
		paths = append(paths, file.Path)
		admitted[file.Path] = nil
	}
	if _, ok := admitted[path]; !ok {
		return nil, diagnostics, omittedDocumentError(path, diagnostics, false)
	}
	slices.Sort(paths)
	components := project.ComponentLayout(admitted).GraphComponents()
	if _, ok := admitted[project.TypeScriptDeclarationsPath]; ok {
		data, err := s.catalog.Read(ctx, project.TypeScriptDeclarationsPath)
		if err != nil {
			return nil, diagnostics, err
		}
		declarations, err := decodeDeclarations(data)
		if err != nil {
			return nil, diagnostics, err
		}
		components = withTypeScript(components, declarations.Root, &declarations.TypeScriptDeclarations, nil)
	}
	session, err := shared.NewSession(cganalysis.Snapshot{ID: s.SnapshotID(), Documents: paths, Components: components}, s, opts.CodeGraph)
	return session, diagnostics, err
}
