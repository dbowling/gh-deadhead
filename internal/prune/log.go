package prune

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/dbowling/gh-deadhead/internal/gitx"
)

// TrashPrefix is where deleted tips are kept alive. These refs show up in
// `git log --all`.
const TrashPrefix = "refs/gh-deadhead/trash/"

// Entry kinds.
const (
	KindBranch   = "branch"
	KindRemote   = "remote"
	KindStash    = "stash"
	stashSuffix  = "-stash"
	remoteSuffix = "-remote" // keeps remote trash refs apart from local ones
)

// ConfigEntry is one `branch.<name>.*` setting.
type ConfigEntry struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// Entry is one line of the undo log.
type Entry struct {
	Kind     string        `json:"kind"` // KindBranch or KindRemote
	Remote   string        `json:"remote,omitempty"`
	Time     time.Time     `json:"time"`
	Name     string        `json:"name"`
	SHA      string        `json:"sha"`
	Ref      string        `json:"ref"`
	Config   []ConfigEntry `json:"config,omitempty"` // upstream and other branch settings
	PR       int           `json:"pr,omitempty"`
	Worktree string        `json:"worktree,omitempty"`
	Message  string        `json:"message,omitempty"` // stash message
}

func logPath(ctx context.Context, g gitx.Runner) (string, error) {
	common, err := g.String(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", err
	}
	return filepath.Join(common, "gh-deadhead", "undo.jsonl"), nil
}

// ReadLog returns the entries, oldest first. Unreadable lines are skipped.
func ReadLog(ctx context.Context, dir string) ([]Entry, error) {
	path, err := logPath(ctx, gitx.Runner{Dir: dir})
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Entry
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var e Entry
		if json.Unmarshal(sc.Bytes(), &e) == nil && e.Name != "" {
			out = append(out, e)
		}
	}
	return out, sc.Err()
}

func appendLog(path string, e Entry) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(append(line, '\n'))
	serr := f.Sync()
	cerr := f.Close()
	for _, err := range []error{werr, serr, cerr} {
		if err != nil {
			return err
		}
	}
	return nil
}

// rewriteLog atomically keeps only the entries for which keep returns true.
func rewriteLog(ctx context.Context, dir string, keep func(Entry) bool) error {
	entries, err := ReadLog(ctx, dir)
	if err != nil {
		return err
	}
	path, err := logPath(ctx, gitx.Runner{Dir: dir})
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	for _, e := range entries {
		if keep(e) {
			line, err := json.Marshal(e)
			if err != nil {
				return err
			}
			buf.Write(append(line, '\n'))
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
