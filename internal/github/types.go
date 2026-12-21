// Package github fetches pull request data for local branch names. Only the
// names of branches that exist locally are queried; the repository's PR list is
// never enumerated.
package github

import (
	"context"
	"strings"
	"time"
)

// RepoInfo is what we need to know about the repository.
type RepoInfo struct {
	Host          string
	Owner, Name   string
	DefaultBranch string
	// Parent is set when the repository is a fork. PRs for a fork's branches
	// live in the parent repository.
	ParentOwner, ParentName string
}

// ForcePush is one HeadRefForcePushedEvent.
type ForcePush struct {
	Before string `json:"before"`
	After  string `json:"after"`
}

// PR is one pull request.
type PR struct {
	Number          int         `json:"number"`
	State           string      `json:"state"` // OPEN, CLOSED, MERGED
	Draft           bool        `json:"draft"`
	URL             string      `json:"url"`
	Title           string      `json:"title"`
	HeadRef         string      `json:"head_ref"`
	BaseRef         string      `json:"base_ref"`
	HeadOID         string      `json:"head_oid"`
	HeadOwner       string      `json:"head_owner"`
	MergeCommit     string      `json:"merge_commit,omitempty"`
	CreatedAt       time.Time   `json:"created_at"`
	MergedAt        *time.Time  `json:"merged_at,omitempty"`
	Commits         []string    `json:"commits"`
	CommitsTotal    int         `json:"commits_total"`
	ForcePushes     []ForcePush `json:"force_pushes"`
	ForcePushesMore bool        `json:"force_pushes_truncated,omitempty"`
}

// Merged reports whether the PR was merged.
func (p PR) Merged() bool { return p.State == "MERGED" }

// HasCommit reports whether sha is among the PR's commits.
func (p PR) HasCommit(sha string) bool {
	for _, c := range p.Commits {
		if c == sha {
			return true
		}
	}
	return false
}

// Result of looking up one head name.
type Result struct {
	PRs []PR `json:"prs"` // newest first
	// More is true when more PRs share the name than were returned.
	More bool `json:"more,omitempty"`
}

// Client is the GitHub surface the engine uses. Tests supply a fake.
type Client interface {
	RepoInfo(ctx context.Context) (RepoInfo, error)
	// PullRequests returns PRs by head branch name.
	PullRequests(ctx context.Context, names []string) (map[string]Result, error)
	// CheckDeletion returns, per branch name, why it must not be deleted on
	// GitHub. It is never cached.
	CheckDeletion(ctx context.Context, names []string) (map[string][]string, error)
}

// SameOwner compares GitHub logins case-insensitively.
func SameOwner(a, b string) bool { return strings.EqualFold(a, b) }

// Fake is an in-memory Client for tests.
type Fake struct {
	Info  RepoInfo
	ByRef map[string][]PR
	// Queries records every PullRequests call's names.
	Queries [][]string
	Err     error
	// Blocked is what CheckDeletion reports, per branch.
	Blocked map[string][]string
}

// CheckDeletion implements Client.
func (f *Fake) CheckDeletion(_ context.Context, names []string) (map[string][]string, error) {
	if f.Err != nil {
		return nil, f.Err
	}
	out := map[string][]string{}
	for _, n := range names {
		out[n] = f.Blocked[n]
	}
	return out, nil
}

// RepoInfo implements Client.
func (f *Fake) RepoInfo(context.Context) (RepoInfo, error) { return f.Info, f.Err }

// PullRequests implements Client.
func (f *Fake) PullRequests(_ context.Context, names []string) (map[string]Result, error) {
	f.Queries = append(f.Queries, append([]string(nil), names...))
	if f.Err != nil {
		return nil, f.Err
	}
	out := map[string]Result{}
	for _, n := range names {
		out[n] = Result{PRs: f.ByRef[n]}
	}
	return out, nil
}
