package github

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// REST is satisfied by go-gh's *api.RESTClient.
type REST interface {
	DoWithContext(ctx context.Context, method, path string, body io.Reader, response interface{}) error
}

const safetyQueryHead = `query($owner: String!, $name: String!, $h: String!, $q: String!) {
  repository(owner: $owner, name: $name) {
    head: pullRequests(headRefName: $h, states: OPEN, first: 50) {
      pageInfo { hasNextPage }
      nodes { number headRepositoryOwner { login } }
    }
    base: pullRequests(baseRefName: $h, states: OPEN, first: 10) { nodes { number } }
    ref(qualifiedName: $q) { branchProtectionRule { allowsDeletions } }
  }
}`

type openPRs struct {
	PageInfo struct{ HasNextPage bool }
	Nodes    []struct {
		Number    int
		HeadOwner *struct{ Login string } `json:"headRepositoryOwner"`
	}
}

type safetyResp struct {
	Repository struct {
		Head openPRs
		Base openPRs
		Ref  *struct {
			BranchProtectionRule *struct{ AllowsDeletions bool }
		}
	}
}

// CheckDeletion returns, per branch name, the reasons GitHub gives for not
// deleting it. An empty list means allowed. It never uses cached data, and any
// error means the caller must not delete.
func (r *Real) CheckDeletion(ctx context.Context, names []string) (map[string][]string, error) {
	info, err := r.RepoInfo(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string][]string{}
	for _, n := range dedupe(names) {
		reasons, err := r.checkOne(ctx, info, n)
		if err != nil {
			return nil, fmt.Errorf("checking %s on GitHub: %w", n, err)
		}
		out[n] = reasons
	}
	return out, nil
}

func (r *Real) checkOne(ctx context.Context, info RepoInfo, branch string) ([]string, error) {
	reasons := []string{}
	if branch == info.DefaultBranch {
		reasons = append(reasons, "it is the repository's default branch")
	}
	query := func(owner, name string) (safetyResp, error) {
		var resp safetyResp
		err := r.gql.DoWithContext(ctx, safetyQueryHead, map[string]interface{}{
			"owner": owner, "name": name, "h": branch, "q": "refs/heads/" + branch}, &resp)
		return resp, err
	}
	here, err := query(info.Owner, info.Name)
	if err != nil {
		return nil, err
	}
	// Open PRs from this branch can live here or, for a fork, in the parent.
	heads := []openPRs{here.Repository.Head}
	if info.ParentOwner != "" {
		up, err := query(info.ParentOwner, info.ParentName)
		if err != nil {
			return nil, err
		}
		heads = append(heads, up.Repository.Head)
	}
	for _, h := range heads {
		for _, p := range h.Nodes {
			if p.HeadOwner == nil || SameOwner(p.HeadOwner.Login, info.Owner) {
				reasons = append(reasons, fmt.Sprintf("open PR #%d uses it as its head", p.Number))
			}
		}
		if h.PageInfo.HasNextPage {
			reasons = append(reasons, "too many open PRs share this name to check them all")
		}
	}
	for _, p := range here.Repository.Base.Nodes {
		reasons = append(reasons, fmt.Sprintf("open PR #%d is based on it", p.Number))
	}

	repo := "repos/" + url.PathEscape(info.Owner) + "/" + url.PathEscape(info.Name)
	// Rulesets, including organization ones, that apply to this branch.
	var rules []struct{ Type string }
	if err := r.rest.DoWithContext(ctx, http.MethodGet, repo+"/rules/branches/"+escapeRef(branch)+"?per_page=100", nil, &rules); err != nil {
		return nil, err
	}
	for _, rule := range rules {
		if rule.Type == "deletion" {
			reasons = append(reasons, "a ruleset restricts deleting it")
			break
		}
	}
	// Classic branch protection.
	var br struct {
		Protection struct{ Enabled bool }
	}
	if err := r.rest.DoWithContext(ctx, http.MethodGet, repo+"/branches/"+escapeRef(branch), nil, &br); err != nil {
		return nil, err
	}
	if br.Protection.Enabled {
		ref := here.Repository.Ref
		switch {
		case ref == nil || ref.BranchProtectionRule == nil:
			reasons = append(reasons, "branch protection applies and its deletion setting cannot be read")
		case !ref.BranchProtectionRule.AllowsDeletions:
			reasons = append(reasons, "branch protection does not allow deleting it")
		}
	}
	return reasons, nil
}

// escapeRef escapes each path segment, keeping the slashes of a branch name.
func escapeRef(ref string) string {
	parts := strings.Split(ref, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return strings.Join(parts, "/")
}
