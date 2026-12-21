package github

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
)

// stub answers both GraphQL and REST from canned JSON.
type stub struct {
	info    string
	safety  map[string]string // owner -> repository JSON
	rest    map[string]string // path -> JSON
	restErr error
	paths   []string
}

func (s *stub) DoWithContext(_ context.Context, q string, vars map[string]interface{}, resp interface{}) error {
	body := s.info
	if strings.Contains(q, "allowsDeletions") {
		body = s.safety[vars["owner"].(string)]
	}
	return json.Unmarshal([]byte(`{"repository":`+body+`}`), resp)
}

type stubREST struct{ s *stub }

func (r stubREST) DoWithContext(_ context.Context, _, path string, _ io.Reader, resp interface{}) error {
	r.s.paths = append(r.s.paths, path)
	if r.s.restErr != nil {
		return r.s.restErr
	}
	rules := strings.Contains(path, "/rules/")
	for suffix, body := range r.s.rest {
		// "/rules/branches/x" also contains "/branches/x".
		if strings.Contains(path, suffix) && rules == strings.HasPrefix(suffix, "/rules/") {
			return json.Unmarshal([]byte(body), resp)
		}
	}
	return errors.New("unexpected path " + path)
}

const clear = `{"head":{"nodes":[]},"base":{"nodes":[]},"ref":{"branchProtectionRule":null}}`

func newStub() *stub {
	return &stub{
		info:   `{"name":"proj","owner":{"login":"me"},"defaultBranchRef":{"name":"main"}}`,
		safety: map[string]string{"me": clear},
		rest:   map[string]string{"/rules/branches/": `[]`, "/branches/feat/x": `{"protection":{"enabled":false}}`, "/branches/main": `{}`},
	}
}

func check(t *testing.T, s *stub, branch string) []string {
	t.Helper()
	got, err := New(s, stubREST{s}, "github.com", "me", "proj").CheckDeletion(context.Background(), []string{branch})
	if err != nil {
		t.Fatal(err)
	}
	return got[branch]
}

func TestCheckDeletion(t *testing.T) {
	s := newStub()
	if r := check(t, s, "feat/x"); len(r) != 0 {
		t.Fatalf("clean branch blocked: %v", r)
	}
	if s.paths[0] != "repos/me/proj/rules/branches/feat/x?per_page=100" {
		t.Fatalf("path %s", s.paths[0])
	}
	cases := map[string]struct {
		change func(*stub)
		want   string
	}{
		"own open head": {func(s *stub) {
			s.safety["me"] = `{"head":{"nodes":[{"number":3,"headRepositoryOwner":{"login":"Me"}}]},"base":{"nodes":[]}}`
		}, "#3 uses it as its head"},
		"open base": {func(s *stub) {
			s.safety["me"] = `{"head":{"nodes":[]},"base":{"nodes":[{"number":8}]}}`
		}, "#8 is based on it"},
		"too many": {func(s *stub) {
			s.safety["me"] = `{"head":{"pageInfo":{"hasNextPage":true},"nodes":[]},"base":{"nodes":[]}}`
		}, "too many"},
		"ruleset": {func(s *stub) { s.rest["/rules/branches/"] = `[{"type":"deletion"}]` }, "ruleset"},
		"protection forbids": {func(s *stub) {
			s.rest["/branches/feat/x"] = `{"protection":{"enabled":true}}`
			s.safety["me"] = `{"head":{"nodes":[]},"base":{"nodes":[]},"ref":{"branchProtectionRule":{"allowsDeletions":false}}}`
		}, "does not allow"},
		"protection unreadable": {func(s *stub) { s.rest["/branches/feat/x"] = `{"protection":{"enabled":true}}` }, "cannot be read"},
	}
	for name, c := range cases {
		s := newStub()
		c.change(s)
		if r := check(t, s, "feat/x"); len(r) != 1 || !strings.Contains(r[0], c.want) {
			t.Errorf("%s: %v", name, r)
		}
	}
	// Someone else's fork using the same head name does not block ours.
	s = newStub()
	s.safety["me"] = `{"head":{"nodes":[{"number":3,"headRepositoryOwner":{"login":"stranger"}}]},"base":{"nodes":[]}}`
	if r := check(t, s, "feat/x"); len(r) != 0 {
		t.Fatalf("%v", r)
	}
	if r := check(t, newStub(), "main"); len(r) != 1 || !strings.Contains(r[0], "default branch") {
		t.Fatalf("%v", r)
	}
}

func TestCheckDeletionLooksAtParentAndFailsClosed(t *testing.T) {
	s := newStub()
	s.info = `{"name":"proj","owner":{"login":"me"},"isFork":true,"parent":{"name":"proj","owner":{"login":"up"}}}`
	s.safety["up"] = `{"head":{"nodes":[{"number":12,"headRepositoryOwner":{"login":"me"}}]},"base":{"nodes":[{"number":99}]}}`
	if r := check(t, s, "feat/x"); len(r) != 1 || !strings.Contains(r[0], "#12") {
		t.Fatalf("%v", r) // the parent's base branches are not ours
	}
	s = newStub()
	s.restErr = errors.New("403")
	if _, err := New(s, stubREST{s}, "github.com", "me", "proj").CheckDeletion(context.Background(), []string{"feat/x"}); err == nil {
		t.Fatal("an API error must not read as allowed")
	}
}
