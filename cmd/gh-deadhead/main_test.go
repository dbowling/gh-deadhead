package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/dbowling/gh-deadhead/internal/gittest"
)

func TestVersion(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run(context.Background(), []string{"--version"}, &out, &errb); code != exitOK {
		t.Fatalf("exit %d", code)
	}
	if !strings.HasPrefix(out.String(), "gh-deadhead ") {
		t.Fatalf("unexpected output %q", out.String())
	}
}

func TestNoArgsIsUsageError(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run(context.Background(), nil, &out, &errb); code != exitUsage {
		t.Fatalf("exit %d", code)
	}
}

func TestListJSON(t *testing.T) {
	e := gittest.New(t)
	e.PushBranch("feat/login", func() { e.Replace(e.Dev, 3, "login") })
	e.MergeCommit("feat/login")

	var out, errb bytes.Buffer
	code := run(context.Background(), []string{"list", "--json", "--no-github", "-C", e.Dev}, &out, &errb)
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	var res struct {
		Base     string
		Branches []struct{ Name, Group, Level string }
	}
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Base != "main" {
		t.Fatalf("base %q", res.Base)
	}
	found := false
	for _, b := range res.Branches {
		if b.Name == "feat/login" {
			found = b.Group == "clearly-merged" && b.Level == "safe"
		}
	}
	if !found {
		t.Fatalf("feat/login not classified safe: %s", out.String())
	}
}

func TestListBadConfidence(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run(context.Background(), []string{"list", "--confidence", "bogus"}, &out, &errb); code != exitUsage {
		t.Fatalf("exit %d", code)
	}
}
