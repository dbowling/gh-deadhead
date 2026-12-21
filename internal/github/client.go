package github

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/cli/go-gh/v2/pkg/api"
	"github.com/cli/go-gh/v2/pkg/repository"
)

// GraphQL is satisfied by go-gh's *api.GraphQLClient; tests substitute an
// httptest-backed implementation.
type GraphQL interface {
	DoWithContext(ctx context.Context, query string, variables map[string]interface{}, response interface{}) error
}

// Real talks to GitHub through GraphQL, batching branch names with aliases.
type Real struct {
	gql     GraphQL
	rest    REST
	info    RepoInfo
	infoErr error
	once    sync.Once
	owner   string
	name    string
	host    string
	// ChunkSize is how many names go into one query.
	ChunkSize int
	// Parallel is how many queries run at once.
	Parallel int
}

// NewFromRemoteURL builds a client for the repository a git remote points at,
// using the host and auth from the user's gh configuration.
func NewFromRemoteURL(remoteURL string) (*Real, error) {
	repo, err := repository.Parse(remoteURL)
	if err != nil {
		return nil, fmt.Errorf("remote %q is not a GitHub repository: %w", remoteURL, err)
	}
	gql, err := api.NewGraphQLClient(api.ClientOptions{Host: repo.Host, Timeout: 30 * time.Second})
	if err != nil {
		return nil, err
	}
	rest, err := api.NewRESTClient(api.ClientOptions{Host: repo.Host, Timeout: 30 * time.Second})
	if err != nil {
		return nil, err
	}
	return New(gql, rest, repo.Host, repo.Owner, repo.Name), nil
}

// New wraps any GraphQL and REST implementations.
func New(gql GraphQL, rest REST, host, owner, name string) *Real {
	return &Real{gql: gql, rest: rest, host: host, owner: owner, name: name, ChunkSize: 10, Parallel: 4}
}

const repoQuery = `query($owner: String!, $name: String!) {
  repository(owner: $owner, name: $name) {
    name
    owner { login }
    defaultBranchRef { name }
    isFork
    parent { name owner { login } }
  }
}`

// RepoInfo implements Client.
func (r *Real) RepoInfo(ctx context.Context) (RepoInfo, error) {
	r.once.Do(func() {
		var resp struct {
			Repository struct {
				Name  string
				Owner struct{ Login string }
				// nullable for empty repositories
				DefaultBranchRef *struct{ Name string }
				IsFork           bool
				Parent           *struct {
					Name  string
					Owner struct{ Login string }
				}
			}
		}
		if err := r.gql.DoWithContext(ctx, repoQuery, map[string]interface{}{"owner": r.owner, "name": r.name}, &resp); err != nil {
			r.infoErr = err
			return
		}
		rr := resp.Repository
		r.info = RepoInfo{Host: r.host, Owner: rr.Owner.Login, Name: rr.Name}
		if rr.DefaultBranchRef != nil {
			r.info.DefaultBranch = rr.DefaultBranchRef.Name
		}
		if rr.IsFork && rr.Parent != nil {
			r.info.ParentOwner, r.info.ParentName = rr.Parent.Owner.Login, rr.Parent.Name
		}
	})
	return r.info, r.infoErr
}

const prFields = `
number state isDraft url title headRefName baseRefName headRefOid createdAt mergedAt
headRepositoryOwner { login }
mergeCommit { oid }
commits(first: 100) { totalCount nodes { commit { oid } } }
timelineItems(first: 50, itemTypes: [HEAD_REF_FORCE_PUSHED_EVENT]) {
  pageInfo { hasNextPage }
  nodes { ... on HeadRefForcePushedEvent { beforeCommit { oid } afterCommit { oid } } }
}`

type gqlPR struct {
	Number      int
	State       string
	IsDraft     bool
	URL         string
	Title       string
	HeadRefName string
	BaseRefName string
	HeadRefOid  string
	CreatedAt   time.Time
	MergedAt    *time.Time
	HeadOwner   *struct{ Login string } `json:"headRepositoryOwner"`
	MergeCommit *struct {
		OID string `json:"oid"`
	}
	Commits struct {
		TotalCount int
		Nodes      []struct {
			Commit struct {
				OID string `json:"oid"`
			}
		}
	}
	TimelineItems struct {
		PageInfo struct{ HasNextPage bool }
		Nodes    []struct {
			BeforeCommit *struct {
				OID string `json:"oid"`
			}
			AfterCommit *struct {
				OID string `json:"oid"`
			}
		}
	}
}

type gqlConn struct {
	TotalCount int
	PageInfo   struct{ HasNextPage bool }
	Nodes      []gqlPR
}

func (g gqlPR) toPR() PR {
	p := PR{Number: g.Number, State: g.State, Draft: g.IsDraft, URL: g.URL, Title: g.Title,
		HeadRef: g.HeadRefName, BaseRef: g.BaseRefName, HeadOID: g.HeadRefOid,
		CreatedAt: g.CreatedAt, MergedAt: g.MergedAt, CommitsTotal: g.Commits.TotalCount,
		Commits: []string{}, ForcePushes: []ForcePush{}}
	if g.HeadOwner != nil {
		p.HeadOwner = g.HeadOwner.Login
	}
	if g.MergeCommit != nil {
		p.MergeCommit = g.MergeCommit.OID
	}
	for _, n := range g.Commits.Nodes {
		p.Commits = append(p.Commits, n.Commit.OID)
	}
	for _, n := range g.TimelineItems.Nodes {
		if n.BeforeCommit != nil && n.AfterCommit != nil {
			p.ForcePushes = append(p.ForcePushes, ForcePush{Before: n.BeforeCommit.OID, After: n.AfterCommit.OID})
		}
	}
	p.ForcePushesMore = g.TimelineItems.PageInfo.HasNextPage
	return p
}

// target is where PRs live: the parent when this repository is a fork.
func (r *Real) target(ctx context.Context) (string, string) {
	if info, err := r.RepoInfo(ctx); err == nil && info.ParentOwner != "" {
		return info.ParentOwner, info.ParentName
	}
	return r.owner, r.name
}

// buildQuery makes one query with an aliased connection per name. Names travel
// as variables, never spliced into the query text.
func buildQuery(n int) string {
	var decl, body strings.Builder
	for i := 0; i < n; i++ {
		fmt.Fprintf(&decl, ", $h%d: String!", i)
		fmt.Fprintf(&body, "    b%d: pullRequests(headRefName: $h%d, first: 10, orderBy: {field: CREATED_AT, direction: DESC}) {\n"+
			"      totalCount pageInfo { hasNextPage } nodes { ...F }\n    }\n", i, i)
	}
	return "query($owner: String!, $name: String!" + decl.String() + ") {\n  repository(owner: $owner, name: $name) {\n" +
		body.String() + "  }\n}\nfragment F on PullRequest {" + prFields + "\n}"
}

// PullRequests implements Client.
func (r *Real) PullRequests(ctx context.Context, names []string) (map[string]Result, error) {
	names = dedupe(names)
	owner, name := r.target(ctx)
	size := r.ChunkSize
	if size < 1 {
		size = 10
	}
	var chunks [][]string
	for i := 0; i < len(names); i += size {
		chunks = append(chunks, names[i:min(i+size, len(names))])
	}
	out := map[string]Result{}
	var mu sync.Mutex
	var firstErr error
	sem := make(chan struct{}, max(r.Parallel, 1))
	var wg sync.WaitGroup
	for _, chunk := range chunks {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			vars := map[string]interface{}{"owner": owner, "name": name}
			for i, n := range chunk {
				vars[fmt.Sprintf("h%d", i)] = n
			}
			var resp struct {
				Repository map[string]gqlConn
			}
			err := r.gql.DoWithContext(ctx, buildQuery(len(chunk)), vars, &resp)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				return
			}
			for i, n := range chunk {
				conn := resp.Repository[fmt.Sprintf("b%d", i)]
				res := Result{PRs: []PR{}, More: conn.PageInfo.HasNextPage}
				for _, g := range conn.Nodes {
					res.PRs = append(res.PRs, g.toPR())
				}
				out[n] = res
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	return out, nil
}

func dedupe(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}
