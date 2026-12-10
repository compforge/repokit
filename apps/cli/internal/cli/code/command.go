// Package code maps RepoKit code analysis capabilities to CLI commands.
package code

import (
	cmdutil "github.com/compforge/repokit/apps/cli/internal/cli/command"
	"github.com/spf13/cobra"
)

// NewCommand groups code analysis operations under a single domain entrypoint.
// +spec=Deadcode analysis is exposed as code dead, with shared repository and output options inherited from the root command.
// +link=component://docs/code.md
func NewCommand(opts *cmdutil.Options) *cobra.Command {
	root := &cobra.Command{
		Use:   "code",
		Short: "Trace code relationships to understand behavior and assess changes",
		Long: `When reading or changing existing code, use repocli code to find the relevant
source and decide where to edit and what to verify. Follow static relationships
from a specific declaration across files, even when several symbols share a name.

  outline    What does this file or type contain, and where are the declarations?
  callers    Who calls this function, and which entry points might be affected?
  callees    Where does this function delegate its work?
  hierarchy  Which types implement this interface or extend this type?
  dead       Which declarations might this change have left unused? Use --base.

Locate a declaration with rg --column or use outline if you know the file.
For callers, callees, and hierarchy, run from the repository root and pass the
declaration name's file:line:column to --at. Read the relevant source and check
registrations and bindings when following callbacks or dynamic dispatch.`,
	}
	root.AddCommand(newOutlineCommand(opts), newDeadCommand(opts), newCallersCommand(opts), newCalleesCommand(opts), newHierarchyCommand(opts))
	return root
}
