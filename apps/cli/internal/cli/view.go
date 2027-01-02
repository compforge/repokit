package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	cg "github.com/compforge/codegraph"
	cganalysis "github.com/compforge/codegraph/pkg/analysis"
	"github.com/compforge/codegraph/semantics/typescript/tsgo"
	cmdutil "github.com/compforge/repokit/apps/cli/internal/cli/command"
	"github.com/compforge/repokit/apps/cli/internal/viewer"
	"github.com/compforge/repokit/toolkit/go"
	"github.com/compforge/repokit/toolkit/go/errs"
	"github.com/spf13/cobra"
)

func newViewCommand(opts *cmdutil.Options) *cobra.Command {
	var addr, code, category, environment string
	var maxDocuments, limit int
	var diagnostics bool
	var level string
	var view repokit.ViewOptions
	command := &cobra.Command{
		Use: "view", Short: "Browse the working tree code graph or report diagnostics",
		Long: `Capture tracked and non-ignored working-tree files and build the code graph.
Browse components while analysis runs. Open the graph or diagnostics when ready.
Use Refresh to capture edits.
With --diagnostics, print one report and exit without starting a server.
Counts cover the full selected graph. Samples include diagnostics and missed bindings. Filter by code or category to include analysis boundaries.
--timeout bounds each build. The web server runs until interrupted.`,
		Example: `  repocli view
  repocli view --component api --component lib
  repocli view --level O0
  repocli view --diagnostics --level O2 --workers 2
  repocli view --typescript-environment /tmp/typescript-environment.json
  repocli view --diagnostics --category unknown --limit 10
  repocli view --diagnostics --code unresolved_import --limit 10 --json`,
		Args: cobra.NoArgs,
		PreRunE: func(cmd *cobra.Command, _ []string) error {
			if opts.Timeout <= 0 {
				return fmt.Errorf("--timeout must be positive")
			}
			if maxDocuments <= 0 {
				return fmt.Errorf("--max-documents must be positive")
			}
			view.Level = cganalysis.Level(strings.ToUpper(level))
			switch view.Level {
			case cganalysis.O0, cganalysis.O1, cganalysis.O2:
			default:
				return fmt.Errorf("--level must be O0, O1 or O2")
			}
			if view.Workers < 0 {
				return fmt.Errorf("--workers must be nonnegative")
			}
			if !diagnostics {
				if opts.JSON || cmd.Flags().Changed("code") || cmd.Flags().Changed("category") || cmd.Flags().Changed("limit") {
					return fmt.Errorf("--json, --code, --category and --limit require view --diagnostics")
				}
				return viewer.ValidateAddress(addr)
			}
			if cmd.Flags().Changed("addr") {
				return fmt.Errorf("--addr cannot be used with --diagnostics")
			}
			if _, ok := (cganalysis.GraphReport{}).DiagnosticCounts()[cg.DiagnosticCategory(category)]; cmd.Flags().Changed("category") && !ok {
				return fmt.Errorf("unknown diagnostic category %q", category)
			}
			if limit < 0 {
				return fmt.Errorf("--limit must be nonnegative")
			}
			return nil
		},
		RunE: func(command *cobra.Command, _ []string) error {
			session := repokit.ViewSession{Options: view, DisableTypeScriptDiscovery: environment == "off"}
			load := func(ctx context.Context, onCapture viewer.OnCapture) (*repokit.GraphSnapshot, error) {
				session.Options.OnCapture = onCapture
				buildCtx, cancel := context.WithTimeout(ctx, opts.Timeout)
				defer cancel()
				if environment != "" && environment != "off" {
					env, err := readTypeScriptEnvironment(environment)
					if err != nil {
						return nil, fmt.Errorf("load TypeScript environment %q: %w", environment, err)
					}
					session.TypeScript = env
				}
				graph, err := session.Graph(buildCtx, opts.Repository, maxDocuments)
				if errors.Is(err, cg.ErrBuildBudget) {
					return nil, viewBudgetError(view.Level, opts.Repository, err)
				}
				return graph, err
			}
			if diagnostics {
				g, err := load(command.Context(), nil)
				if err != nil {
					return executionFailure(err)
				}
				if err := writeViewReport(command.OutOrStdout(), summarizeView(g, code, cg.DiagnosticCategory(category), limit), opts.JSON); err != nil {
					return executionFailure(err)
				}
				return nil
			}
			if err := viewer.Run(command.Context(), addr, load, command.OutOrStdout()); err != nil {
				return executionFailure(err)
			}
			return nil
		},
	}
	command.Flags().StringVar(&addr, "addr", "127.0.0.1:5484", "loopback listen address (port 0 chooses a free port)")
	command.Flags().StringVar(&environment, "typescript-environment", "", "CodeGraph environment JSON file, or off to disable automatic local dependency discovery")
	command.Flags().StringSliceVar(&view.Components, "component", nil, "component root relative to checkout (repeat to analyze several together)")
	command.Flags().StringVar(&level, "level", "O1", "analysis depth: O0 declarations, O1 cross-file dependencies, O2 all supported uses")
	command.Flags().IntVar(&view.Workers, "workers", 0, "parallel document extractions (0 selects up to 4)")
	command.Flags().IntVar(&maxDocuments, "max-documents", 10000, "maximum text documents to analyze")
	command.Flags().BoolVar(&diagnostics, "diagnostics", false, "print one graph diagnostic report and exit (supports --json)")
	command.Flags().StringVar(&code, "code", "", "filter --diagnostics details by exact code, e.g. dynamic_call")
	command.Flags().StringVar(&category, "category", "", "filter --diagnostics by internal, external, environment, dynamic, unsupported or unknown")
	command.Flags().IntVar(&limit, "limit", 5, "maximum --diagnostics details (0 for all matches)")
	return command
}

// +spec=Explicit environment files bypass automatic dependency discovery.
// +link=repo://docs/view.md
func readTypeScriptEnvironment(path string) (*tsgo.Environment, error) {
	const maxBytes = 128 << 20
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxBytes {
		return nil, fmt.Errorf("declaration environment exceeds %d bytes", maxBytes)
	}
	var env tsgo.Environment
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, err
	}
	if env.Project.Files == nil || (env.Declarations.Globals == nil && env.Declarations.Modules == nil) {
		return nil, fmt.Errorf("expected declarations and project.files from CodeGraph --environment")
	}
	return &env, nil
}

func viewBudgetError(level cganalysis.Level, repository string, cause error) error {
	hint := "Select component roots with --component or fewer documents with --max-documents."
	switch level {
	case cganalysis.O2:
		hint = "Try --level O1 for cross-file dependencies or narrow the scope with --component."
	case cganalysis.O1:
		hint = "Try --level O0 for declarations or narrow the scope with --component."
	}
	return &errs.Error{Code: "graph.failed", Op: "graph", Subject: repository, Message: "Graph exceeds the analysis budget.", Hint: hint, Cause: cause}
}
