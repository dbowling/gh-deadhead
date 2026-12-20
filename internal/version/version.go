// Package version holds build metadata, set via -ldflags by the release build.
package version

// Version is the release version. Overridden at build time.
var Version = "dev"

// MinGit is the minimum supported git version. It is the first release with
// `git merge-tree --write-tree`, the newest command this tool relies on.
const MinGit = "2.38.0"
