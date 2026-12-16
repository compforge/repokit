package cli

import (
	"context"
	"fmt"

	cmdutil "github.com/compforge/repokit/apps/cli/internal/cli/command"
	"github.com/compforge/repokit/apps/cli/internal/viewer"
	"github.com/compforge/repokit/toolkit/go"
	"github.com/spf13/cobra"
)

func newViewCommand(opts *cmdutil.Options) *cobra.Command {
	var addr, code string
	var maxDocuments, limit int
	var diagnostics bool
	command := &cobra.Command{
		Use: "view", Short: "Browse the working tree code graph or report diagnostics",
		Long: `Capture tracked and non-ignored working-tree files and build the code graph.
By default, serve an embedded local web UI. Use Refresh to capture edits.
With --diagnostics, print one report and exit without starting a server.
Counts cover the full selected graph. Samples omit dynamic calls unless explicitly requested.
--timeout bounds each build. The web server runs until interrupted.`,
		Example: `  repocli view
  repocli view --diagnostics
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
				if opts.JSON || cmd.Flags().Changed("code") || cmd.Flags().Changed("limit") {
					return fmt.Errorf("--json, --code and --limit require view --diagnostics")
				}
				return viewer.ValidateAddress(addr)
			}
			if cmd.Flags().Changed("addr") {
				return fmt.Errorf("--addr cannot be used with --diagnostics")
			}
			if limit < 0 {
				return fmt.Errorf("--limit must be nonnegative")
			}
			return nil
		},
		RunE: func(command *cobra.Command, _ []string) error {
			load := func(ctx context.Context) (*repokit.GraphSnapshot, error) {
				buildCtx, cancel := context.WithTimeout(ctx, opts.Timeout)
				defer cancel()
				return repokit.Graph(buildCtx, repokit.InputRequest{Repository: opts.Repository}, maxDocuments)
			}
			if diagnostics {
				g, err := load(command.Context())
				if err != nil {
					return executionFailure(err)
				}
				if err := writeViewReport(command.OutOrStdout(), summarizeView(g, code, limit), opts.JSON); err != nil {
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
	command.Flags().IntVar(&maxDocuments, "max-documents", 2000, "maximum text documents to analyze")
	command.Flags().BoolVar(&diagnostics, "diagnostics", false, "print one graph diagnostic report and exit (supports --json)")
	command.Flags().StringVar(&code, "code", "", "filter --diagnostics details by exact code, e.g. dynamic_call")
	command.Flags().IntVar(&limit, "limit", 5, "maximum --diagnostics details (0 for all matches)")
	return command
}
