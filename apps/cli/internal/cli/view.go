package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/semantics/typescript/tsgo"
	cmdutil "github.com/compforge/repokit/apps/cli/internal/cli/command"
	"github.com/compforge/repokit/apps/cli/internal/viewer"
	"github.com/compforge/repokit/toolkit/go"
	"github.com/spf13/cobra"
)

func newViewCommand(opts *cmdutil.Options) *cobra.Command {
	var addr, code, category, environment string
	var maxDocuments, limit int
	var diagnostics bool
	command := &cobra.Command{
		Use: "view", Short: "Browse the working tree code graph or report diagnostics",
		Long: `Capture tracked and non-ignored working-tree files and build the code graph.
By default, serve an embedded local web UI. Use Refresh to capture edits.
With --diagnostics, print one report and exit without starting a server.
Counts cover the full selected graph. Samples omit dynamic calls unless filtered by code or category.
--timeout bounds each build. The web server runs until interrupted.`,
		Example: `  repocli view
  repocli view --diagnostics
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
			if !diagnostics {
				if opts.JSON || cmd.Flags().Changed("code") || cmd.Flags().Changed("category") || cmd.Flags().Changed("limit") {
					return fmt.Errorf("--json, --code, --category and --limit require view --diagnostics")
				}
				return viewer.ValidateAddress(addr)
			}
			if cmd.Flags().Changed("addr") {
				return fmt.Errorf("--addr cannot be used with --diagnostics")
			}
			if _, ok := (cg.BuildReport{}).DiagnosticCounts()[cg.DiagnosticCategory(category)]; cmd.Flags().Changed("category") && !ok {
				return fmt.Errorf("unknown diagnostic category %q", category)
			}
			if limit < 0 {
				return fmt.Errorf("--limit must be nonnegative")
			}
			return nil
		},
		RunE: func(command *cobra.Command, _ []string) error {
			var session repokit.ViewSession
			load := func(ctx context.Context) (*repokit.GraphSnapshot, error) {
				buildCtx, cancel := context.WithTimeout(ctx, opts.Timeout)
				defer cancel()
				var resolution cg.ResolutionContext
				if environment == "" {
					return session.Graph(buildCtx, opts.Repository, maxDocuments)
				}
				if environment != "off" {
					env, err := readTypeScriptEnvironment(environment)
					if err != nil {
						return nil, fmt.Errorf("load TypeScript environment %q: %w", environment, err)
					}
					resolution.TypeScriptDeclarations = &env.Declarations
					resolution.TypeScriptProject = &env.Project
				}
				return repokit.GraphWithResolution(buildCtx, repokit.InputRequest{Repository: opts.Repository}, maxDocuments, resolution)
			}
			if diagnostics {
				g, err := load(command.Context())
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
	command.Flags().IntVar(&maxDocuments, "max-documents", 2000, "maximum text documents to analyze")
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
