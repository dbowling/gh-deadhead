package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// Sample is what `config init` writes. It keeps one real key so that later
// edits can attach to the document without losing the comments.
const Sample = `# gh-deadhead settings. Precedence: flags, GH_DEADHEAD_* variables,
# the repository's .gh-deadhead.yml, then ~/.gh-deadhead.yml.
# Protect lists from every source are combined.

# Base branch (default: the GitHub default branch).
# base: main

# Git remote.
# remote: origin

# Preselect and prune at or above: safe, behind-remote or risky.
# confidence: safe

# Fetch the base branch on startup.
# fetch: true

# Treat Git Tower pinned branches as protected.
# respect_tower_pins: true

# Highlight unmerged branches untouched this long, for example 90d.
# stale: 90d

# Age at which "undo --purge" drops undo data.
# undo_retention_days: 90

# Icons: auto, nerd, unicode or ascii.
# icons: auto

# Show file diffs with git's pager (GIT_PAGER or core.pager, such as delta).
# pager: false

# Branches never to delete. "*" matches any characters, slashes included.
protect: []
#   - pattern: release/*
#     comment: long-lived release branches
`

// Init writes the sample. It refuses to replace an existing file without force.
func Init(path string, force bool) error {
	flags := os.O_WRONLY | os.O_CREATE | os.O_EXCL
	if force {
		flags = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	}
	f, err := os.OpenFile(path, flags, 0o644)
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("%s already exists; pass --force to overwrite it", path)
	}
	if err != nil {
		return err
	}
	_, werr := f.WriteString(Sample)
	if err := f.Close(); werr == nil {
		return err
	}
	return werr
}

func scalar(s string) *yaml.Node {
	n := &yaml.Node{}
	n.SetString(s)
	return n
}

// AddProtect appends a rule to the file, keeping its comments. It does nothing
// if the exact pattern is already listed.
func AddProtect(path, pattern, comment string) error {
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := parse(b) // never rewrite a file we do not understand
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	for _, p := range f.Protect {
		if p.Pattern == pattern {
			return nil
		}
	}
	rule := &yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{scalar("pattern"), scalar(pattern)}}
	if comment != "" {
		rule.Content = append(rule.Content, scalar("comment"), scalar(comment))
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return err
	}
	var out []byte
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		// Empty or comments only: append text, which keeps every byte.
		add, err := encode(&yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{
			scalar("protect"), {Kind: yaml.SequenceNode, Content: []*yaml.Node{rule}}}})
		if err != nil {
			return err
		}
		if len(b) > 0 && b[len(b)-1] != '\n' {
			b = append(b, '\n')
		}
		out = append(b, add...)
	} else {
		root := doc.Content[0]
		var seq *yaml.Node
		for i := 0; i+1 < len(root.Content); i += 2 {
			if root.Content[i].Value == "protect" {
				seq = root.Content[i+1]
			}
		}
		if seq == nil {
			seq = &yaml.Node{Kind: yaml.SequenceNode}
			root.Content = append(root.Content, scalar("protect"), seq)
		}
		if seq.Kind != yaml.SequenceNode { // "protect:" with no value
			*seq = yaml.Node{Kind: yaml.SequenceNode, HeadComment: seq.HeadComment, LineComment: seq.LineComment, FootComment: seq.FootComment}
		}
		seq.Style = 0 // "[]" becomes a block list
		seq.Content = append(seq.Content, rule)
		if out, err = encode(&doc); err != nil {
			return err
		}
	}
	if _, err := parse(out); err != nil {
		return fmt.Errorf("refusing to write an unreadable config: %w", err)
	}
	return writeAtomic(path, out)
}

func encode(n *yaml.Node) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(n); err != nil {
		return nil, err
	}
	return buf.Bytes(), enc.Close()
}

func writeAtomic(path string, b []byte) error {
	// Write through a symlink rather than replacing it.
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	mode := os.FileMode(0o644)
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".gh-deadhead-*.tmp")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, werr := tmp.Write(b)
	merr := tmp.Chmod(mode)
	cerr := tmp.Close()
	if err := errors.Join(werr, merr, cerr); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
