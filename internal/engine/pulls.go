package engine

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/dbowling/gh-deadhead/internal/github"
	"github.com/dbowling/gh-deadhead/internal/gitx"
)

// PRRef is one pull request that shares a branch's name.
type PRRef struct {
	Number   int        `json:"number"`
	State    string     `json:"state"`
	Draft    bool       `json:"draft"`
	URL      string     `json:"url"`
	Title    string     `json:"title"`
	Head     string     `json:"head"`
	Base     string     `json:"base"`
	HeadOID  string     `json:"head_oid"`
	MergedAt *time.Time `json:"merged_at,omitempty"`
	Selected bool       `json:"selected"`
	// MatchedBy says why the selected PR was picked: head-oid, contains-tip,
	// force-pushed or most-recent.
	MatchedBy string `json:"matched_by,omitempty"`
}

const maxStackDepth = 6

// prSource memoizes lookups so stacked parents are fetched at most once.
type prSource struct {
	client github.Client
	owner  string
	mu     sync.Mutex
	memo   map[string]github.Result
}

func (p *prSource) load(ctx context.Context, names []string) error {
	got, err := p.client.PullRequests(ctx, names)
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for n, r := range got {
		p.memo[n] = r
	}
	return nil
}

// forNames returns the PRs for any of the names that come from our own
// repository (or our own fork), newest first.
func (p *prSource) forNames(names ...string) ([]github.PR, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	seen := map[int]bool{}
	var out []github.PR
	more := false
	for _, n := range names {
		r := p.memo[n]
		more = more || r.More
		for _, pr := range r.PRs {
			if !seen[pr.Number] && github.SameOwner(pr.HeadOwner, p.owner) {
				seen[pr.Number] = true
				out = append(out, pr)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].Number > out[j].Number
	})
	return out, more
}

func isAncestor(ctx context.Context, g gitx.Runner, a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	code, _, err := g.Status(ctx, "merge-base", "--is-ancestor", a, b)
	return err == nil && code == 0 // a missing object exits 128
}

// pickPR chooses among PRs sharing a name. prs must be newest first.
func pickPR(ctx context.Context, g gitx.Runner, prs []github.PR, tip string) (*github.PR, string) {
	for _, mergedOnly := range []bool{true, false} {
		for i := range prs {
			if prs[i].HeadOID == tip && (!mergedOnly || prs[i].Merged()) {
				return &prs[i], "head-oid"
			}
		}
	}
	for i := range prs {
		if prs[i].Merged() && (prs[i].HasCommit(tip) || isAncestor(ctx, g, tip, prs[i].HeadOID)) {
			return &prs[i], "contains-tip"
		}
	}
	for i := range prs {
		if !prs[i].Merged() {
			continue
		}
		for _, f := range prs[i].ForcePushes {
			if f.Before == tip {
				return &prs[i], "force-pushed"
			}
		}
	}
	if len(prs) > 0 {
		return &prs[0], "most-recent"
	}
	return nil, ""
}

// prVerdict is what the chosen PR says about a branch.
type prVerdict struct {
	pr    *github.PR
	match string
	// level is the PR-based proof level, before any stacked-parent limit.
	level    Level
	evidence *Evidence
	// reason explains why the branch is not in main.
	reason string
	// vetoRisky: PR state rules out a merely "risky" git guess.
	vetoRisky bool
	stacked   bool
}

func judgePR(ctx context.Context, g gitx.Runner, prs []github.PR, tip, base string) prVerdict {
	pr, match := pickPR(ctx, g, prs, tip)
	v := prVerdict{pr: pr, match: match}
	if pr == nil {
		return v
	}
	n := pr.Number
	switch {
	case pr.State == "OPEN":
		kind := "open"
		if pr.Draft {
			kind = "draft"
		}
		v.reason = fmt.Sprintf("%s PR #%d", kind, n)
		v.vetoRisky = true
	case pr.State == "CLOSED":
		v.reason = fmt.Sprintf("PR #%d was closed without merging", n)
		v.vetoRisky = true
	case match == "head-oid":
		v.level = LevelSafe
		v.evidence = &Evidence{Kind: "pr-head", Level: LevelSafe,
			Detail: fmt.Sprintf("merged in PR #%d, whose head is this tip", n)}
	case match == "contains-tip":
		v.level = LevelBehindRemote
		v.evidence = &Evidence{Kind: "behind-pr", Level: LevelBehindRemote,
			Detail: fmt.Sprintf("tip is part of merged PR #%d, which had later commits you have not pulled", n)}
	case match == "force-pushed":
		v.level = LevelRisky
		v.evidence = &Evidence{Kind: "force-pushed", Level: LevelRisky,
			Detail: fmt.Sprintf("tip was force-pushed over in merged PR #%d", n)}
	case isAncestor(ctx, g, pr.HeadOID, tip):
		count := 0
		if out, err := g.String(ctx, "rev-list", "--count", pr.HeadOID+".."+tip); err == nil {
			count, _ = strconv.Atoi(out)
		}
		v.reason = fmt.Sprintf("%d commit(s) after PR #%d merged", count, n)
		v.vetoRisky = true
	default:
		v.reason = fmt.Sprintf("PR #%d with this name merged, but this tip is not part of it", n)
	}
	v.stacked = v.level > LevelNone && pr.BaseRef != base
	return v
}

// stackResolver decides whether work merged into a parent branch reached base.
type stackResolver struct {
	g       gitx.Runner
	src     *prSource
	baseRef string
	base    string
	// local maps branch name to its tip and git-proven level.
	local map[string]localProof
}

type localProof struct {
	tip   string
	level Level
}

// reached returns how sure we are that the commit merged into parent (the
// child's merge commit) is now in base. A parent that merged *before* the child
// landed in it does not count.
func (s *stackResolver) reached(ctx context.Context, merge, parent string, depth int) (Level, error) {
	if depth > maxStackDepth || merge == "" {
		return LevelNone, nil
	}
	if isAncestor(ctx, s.g, merge, s.baseRef) {
		return LevelSafe, nil
	}
	if err := s.src.load(ctx, []string{parent}); err != nil {
		return LevelNone, err
	}
	best := LevelNone
	if l, ok := s.local[parent]; ok && isAncestor(ctx, s.g, merge, l.tip) {
		best = l.level
	}
	prs, _ := s.src.forNames(parent)
	for _, p := range prs {
		if !p.Merged() {
			continue
		}
		containsMerge := p.HasCommit(merge) || p.HeadOID == merge || isAncestor(ctx, s.g, merge, p.HeadOID)
		if !containsMerge {
			continue
		}
		lvl := LevelSafe
		if p.BaseRef != s.base {
			var err error
			if lvl, err = s.reached(ctx, p.MergeCommit, p.BaseRef, depth+1); err != nil {
				return best, err
			}
		}
		if lvl > best {
			best = lvl
		}
	}
	return best, nil
}

func prRefs(prs []github.PR, chosen *github.PR, match string) []PRRef {
	out := []PRRef{}
	for _, p := range prs {
		r := PRRef{Number: p.Number, State: p.State, Draft: p.Draft, URL: p.URL, Title: p.Title,
			Head: p.HeadRef, Base: p.BaseRef, HeadOID: p.HeadOID, MergedAt: p.MergedAt}
		if chosen != nil && p.Number == chosen.Number {
			r.Selected, r.MatchedBy = true, match
		}
		out = append(out, r)
	}
	return out
}
