package github

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// httpGQL posts GraphQL to a plain-HTTP test server, standing in for go-gh.
type httpGQL struct{ url string }

func (h httpGQL) DoWithContext(ctx context.Context, q string, vars map[string]interface{}, resp interface{}) error {
	body, _ := json.Marshal(map[string]interface{}{"query": q, "variables": vars})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, h.url, bytes.NewReader(body))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	var env struct {
		Data   json.RawMessage
		Errors []struct{ Message string }
	}
	if err := json.NewDecoder(res.Body).Decode(&env); err != nil {
		return err
	}
	if len(env.Errors) > 0 {
		return fmt.Errorf("graphql: %s", env.Errors[0].Message)
	}
	return json.Unmarshal(env.Data, resp)
}

var hVar = regexp.MustCompile(`^h(\d+)$`)

type fakeServer struct {
	srv     *httptest.Server
	queries atomic.Int32
	lastQ   atomic.Value
	prs     map[string][]map[string]interface{} // head name -> PR nodes
	more    map[string]bool
}

func newFakeServer(t *testing.T) *fakeServer {
	f := &fakeServer{prs: map[string][]map[string]interface{}{}, more: map[string]bool{}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Query     string
			Variables map[string]interface{}
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if strings.Contains(in.Query, "defaultBranchRef") {
			_, _ = w.Write([]byte(`{"data":{"repository":{"name":"proj","owner":{"login":"me"},"defaultBranchRef":{"name":"trunk"},"isFork":true,"parent":{"name":"proj","owner":{"login":"upstream"}}}}}`))
			return
		}
		f.queries.Add(1)
		f.lastQ.Store(in.Variables)
		repo := map[string]interface{}{}
		for k, v := range in.Variables {
			if m := hVar.FindStringSubmatch(k); m != nil {
				name := v.(string)
				repo["b"+m[1]] = map[string]interface{}{
					"totalCount": len(f.prs[name]),
					"pageInfo":   map[string]interface{}{"hasNextPage": f.more[name]},
					"nodes":      f.prs[name],
				}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"data": map[string]interface{}{"repository": repo}})
	}))
	t.Cleanup(f.srv.Close)
	return f
}

type m = map[string]interface{}

func mergedPRNode() m {
	return m{
		"number": 7, "state": "MERGED", "isDraft": false, "url": "https://example.test/pr/7", "title": "Add login",
		"headRefName": "feat/login", "baseRefName": "trunk", "headRefOid": "aaa",
		"createdAt": "2026-01-01T00:00:00Z", "mergedAt": "2026-01-02T00:00:00Z",
		"headRepositoryOwner": m{"login": "me"},
		"mergeCommit":         m{"oid": "mmm"},
		"commits":             m{"totalCount": 2, "nodes": []m{{"commit": m{"oid": "c1"}}, {"commit": m{"oid": "aaa"}}}},
		"timelineItems": m{"pageInfo": m{"hasNextPage": false}, "nodes": []m{
			{"beforeCommit": m{"oid": "old"}, "afterCommit": m{"oid": "c1"}},
			{}}},
	}
}

func TestPullRequestsParsesAndBatches(t *testing.T) {
	f := newFakeServer(t)
	f.prs["feat/login"] = []map[string]interface{}{mergedPRNode()}
	f.more["bots/update"] = true
	c := New(httpGQL{f.srv.URL}, nil, "github.com", "me", "proj")
	c.ChunkSize = 2

	got, err := c.PullRequests(context.Background(), []string{"feat/login", "bots/update", "feat/login", "none", ""})
	if err != nil {
		t.Fatal(err)
	}
	if n := f.queries.Load(); n != 2 { // 3 distinct names, chunks of 2
		t.Fatalf("queries = %d, want 2", n)
	}
	pr := got["feat/login"].PRs[0]
	if pr.Number != 7 || !pr.Merged() || pr.MergeCommit != "mmm" || pr.HeadOwner != "me" || pr.BaseRef != "trunk" {
		t.Fatalf("%+v", pr)
	}
	if !pr.HasCommit("c1") || pr.CommitsTotal != 2 {
		t.Fatalf("commits %+v", pr)
	}
	if len(pr.ForcePushes) != 1 || pr.ForcePushes[0] != (ForcePush{Before: "old", After: "c1"}) {
		t.Fatalf("force pushes %+v", pr.ForcePushes)
	}
	if !got["bots/update"].More || len(got["none"].PRs) != 0 {
		t.Fatalf("%+v %+v", got["bots/update"], got["none"])
	}
}

func TestBranchNamesAreVariablesNotQueryText(t *testing.T) {
	q := buildQuery(2)
	if strings.Contains(q, "feat/") || !strings.Contains(q, "$h0") || !strings.Contains(q, "$h1") {
		t.Fatal(q)
	}
}

func TestForkQueriesParentAndRepoInfo(t *testing.T) {
	f := newFakeServer(t)
	c := New(httpGQL{f.srv.URL}, nil, "github.com", "me", "proj")
	info, err := c.RepoInfo(context.Background())
	if err != nil || info.DefaultBranch != "trunk" || info.ParentOwner != "upstream" {
		t.Fatalf("%+v %v", info, err)
	}
	if _, err := c.PullRequests(context.Background(), []string{"x"}); err != nil {
		t.Fatal(err)
	}
	if v := f.lastQ.Load().(map[string]interface{}); v["owner"] != "upstream" {
		t.Fatalf("queried %v, want parent repo", v["owner"])
	}
}

func TestCacheTTLAndRefresh(t *testing.T) {
	f := newFakeServer(t)
	f.prs["a"] = []map[string]interface{}{mergedPRNode()}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	c := &Cached{Inner: New(httpGQL{f.srv.URL}, nil, "github.com", "me", "proj"), Dir: t.TempDir() + "/x",
		Key: "github.com/me/proj", TTL: time.Minute, Now: func() time.Time { return now }}
	fetch := func(want int32, names ...string) {
		t.Helper()
		if _, err := c.PullRequests(context.Background(), names); err != nil {
			t.Fatal(err)
		}
		if got := f.queries.Load(); got != want {
			t.Fatalf("queries = %d, want %d", got, want)
		}
	}
	fetch(1, "a")
	fetch(1, "a")      // cached
	fetch(2, "a", "b") // only the miss
	now = now.Add(2 * time.Minute)
	fetch(3, "a") // expired
	c.Refresh = true
	fetch(4, "a")
}

func TestErrorsPropagate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"errors":[{"message":"nope"}]}`))
	}))
	defer srv.Close()
	c := New(httpGQL{srv.URL}, nil, "github.com", "me", "proj")
	if _, err := c.PullRequests(context.Background(), []string{"a"}); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("err %v", err)
	}
}
