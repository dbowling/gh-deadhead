// Package engine classifies local branches as merged or not, using only git
// evidence. GitHub evidence is layered on top in a later milestone.
package engine

import (
	"fmt"
	"strings"
	"time"

	"github.com/dbowling/gh-deadhead/internal/github"
)

// Level is the confidence that a branch's work is in the base.
type Level int

// Levels, lowest to highest. Safe > BehindRemote > Risky.
const (
	LevelNone Level = iota
	LevelRisky
	LevelBehindRemote
	LevelSafe
)

func (l Level) String() string {
	switch l {
	case LevelRisky:
		return "risky"
	case LevelBehindRemote:
		return "behind-remote"
	case LevelSafe:
		return "safe"
	}
	return "none"
}

// MarshalText makes levels serialize as their names.
func (l Level) MarshalText() ([]byte, error) { return []byte(l.String()), nil }

// ParseLevel parses a --confidence value.
func ParseLevel(s string) (Level, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "safe":
		return LevelSafe, nil
	case "behind-remote", "behind", "behind_remote":
		return LevelBehindRemote, nil
	case "risky":
		return LevelRisky, nil
	}
	return LevelNone, fmt.Errorf("unknown confidence %q (want safe, behind-remote or risky)", s)
}

// Group is the top-level tab a branch belongs to.
type Group string

// Groups.
const (
	GroupClearly   Group = "clearly-merged"
	GroupProbably  Group = "probably-merged"
	GroupNotInMain Group = "not-in-main"
)

// Evidence is one proof (or the reason there is none).
type Evidence struct {
	Kind   string `json:"kind"`
	Level  Level  `json:"level"`
	Detail string `json:"detail"`
}

// File is one file changed between merge-base and tip.
type File struct {
	Path    string `json:"path"`
	OldPath string `json:"old_path,omitempty"`
	// Status: A added, M modified, D deleted, R renamed.
	Status string `json:"status"`
	// Marker: "=" same as base now, "~" this version was in base but base
	// changed it later, "!" this version never existed in base.
	Marker string `json:"marker"`
}

// Worktree describes where else a branch is checked out.
type Worktree struct {
	Path      string `json:"path"`
	Main      bool   `json:"main"`
	Locked    bool   `json:"locked"`
	Dirty     int    `json:"dirty_files"`
	Removable bool   `json:"removable"`
}

// Branch is the classification of one local branch.
type Branch struct {
	Name         string `json:"name"`
	Tip          string `json:"tip"`
	Upstream     string `json:"upstream,omitempty"`
	RemoteBranch string `json:"remote_branch,omitempty"`
	RemoteExists *bool  `json:"remote_exists,omitempty"`
	RemoteTip    string `json:"remote_tip,omitempty"`
	Group        Group  `json:"group"`
	Level        Level  `json:"level"`
	// RemoteLevel is how sure we are that the remote branch's tip is in base.
	// "none" when it is unmerged, missing or not available locally.
	RemoteLevel Level      `json:"remote_level"`
	Reason      string     `json:"reason,omitempty"`
	Evidence    []Evidence `json:"evidence"`
	MergeBase   string     `json:"merge_base,omitempty"`
	Ahead       int        `json:"ahead"`
	Behind      int        `json:"behind"`
	Unpushed    int        `json:"unpushed_commits"`
	LastCommit  time.Time  `json:"last_commit"`
	Subject     string     `json:"subject"`
	Current     bool       `json:"current,omitempty"`
	Pinned      bool       `json:"pinned,omitempty"` // Git Tower pin
	// Stale marks an unmerged branch untouched for longer than Options.Stale.
	// It is information only: stale branches are never preselected or pruned.
	Stale       bool      `json:"stale,omitempty"`
	Protected   string    `json:"protected,omitempty"` // why it may not be deleted
	Worktree    *Worktree `json:"worktree,omitempty"`
	Blockers    []string  `json:"blockers"`
	Warnings    []string  `json:"warnings"`
	Files       []File    `json:"files"`
	PR          *PRRef    `json:"pr,omitempty"` // the PR used for evidence
	PRs         []PRRef   `json:"prs"`          // every PR sharing the name
	Selectable  bool      `json:"selectable"`
	Preselected bool      `json:"preselected"`
}

// Result is the full analysis.
type Result struct {
	Remote        string    `json:"remote"`
	Base          string    `json:"base"`
	BaseRef       string    `json:"base_ref"`
	BaseSHA       string    `json:"base_sha"`
	Threshold     Level     `json:"threshold"`
	RemoteChecked bool      `json:"remote_checked"`
	PRData        bool      `json:"pr_data"`
	Warnings      []string  `json:"warnings"`
	Branches      []*Branch `json:"branches"`
	// GitHub is the client used for PR data; nil when unavailable.
	GitHub github.Client `json:"-"`
	// TowerPins says pinned branches are protected.
	TowerPins bool `json:"-"`
}

// Protection is one protect rule.
type Protection struct {
	Match  func(branch string) bool
	Reason string
}

// Options configure Analyze.
type Options struct {
	Dir       string // repository (any worktree)
	Remote    string // default: origin, or the only remote
	Base      string // default: remote HEAD, then main
	NoFetch   bool
	Threshold Level // default Safe
	Workers   int   // default 8
	// GitHub builds a client for the remote's URL. Nil means git evidence only.
	GitHub   func(remoteURL string) (github.Client, error)
	CacheTTL time.Duration // default 15m
	Refresh  bool          // ignore cached PR data
	// OnList, when set, receives the branch names, tips and ages as soon as
	// they are known, before the slower proofs run. The values are copies.
	OnList func([]Branch)
	// Protect lists branches that must not be deleted, matched against both the
	// local and the remote branch name.
	Protect []Protection
	// IgnoreTowerPins stops treating Git Tower pins as protection.
	IgnoreTowerPins bool
	// Stale is the age at which an unmerged branch counts as stale; 0 is off.
	Stale time.Duration
}
