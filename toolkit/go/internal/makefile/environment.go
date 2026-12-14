package makefile

// IsControlVariable identifies settings passed down by a parent Make.
// +spec=RepoKit starts independent Make invocations. Inheriting a parent dry run can report success without executing the requested recipe.
// +link=repo://docs/depot.md
func IsControlVariable(key string) bool {
	switch key {
	case "MAKEFILES", "MAKEFLAGS", "MFLAGS", "MAKEOVERRIDES", "GNUMAKEFLAGS", "MAKELEVEL":
		return true
	}
	return false
}
