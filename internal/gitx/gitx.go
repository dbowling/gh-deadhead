// Package gitx runs the git binary. All helpers here are read-only unless the
// caller passes a mutating subcommand.
package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

// Runner runs git in Dir (or the process cwd when empty).
type Runner struct {
	Dir string
}

// Error is returned when git exits non-zero.
type Error struct {
	Args   []string
	Code   int
	Stderr string
}

func (e *Error) Error() string {
	return fmt.Sprintf("git %s: exit %d: %s", strings.Join(e.Args, " "), e.Code, strings.TrimSpace(e.Stderr))
}

var baseConfig = []string{
	"-c", "core.quotepath=off",
	"-c", "color.ui=false",
	"-c", "log.showSignature=false",
	"-c", "core.pager=cat",
}

func (r Runner) cmd(ctx context.Context, args ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, "git", append(append([]string{}, baseConfig...), args...)...)
	c.Dir = r.Dir
	c.Env = append(os.Environ(),
		"GIT_OPTIONAL_LOCKS=0", // keep status/diff from touching the index
		"GIT_TERMINAL_PROMPT=0",
		"GIT_PAGER=cat",
		"LC_ALL=C",
	)
	return c
}

// Run runs git and returns stdout. A non-zero exit is an *Error.
func (r Runner) Run(ctx context.Context, args ...string) ([]byte, error) {
	return r.RunStdin(ctx, nil, args...)
}

// RunStdin is Run with data on stdin.
func (r Runner) RunStdin(ctx context.Context, stdin io.Reader, args ...string) ([]byte, error) {
	c := r.cmd(ctx, args...)
	c.Stdin = stdin
	var out, errb bytes.Buffer
	c.Stdout, c.Stderr = &out, &errb
	if err := c.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return out.Bytes(), &Error{Args: args, Code: ee.ExitCode(), Stderr: errb.String()}
		}
		return nil, err
	}
	return out.Bytes(), nil
}

// Status runs git and reports its exit code instead of failing on non-zero.
// err is only set when git could not be started.
func (r Runner) Status(ctx context.Context, args ...string) (int, []byte, error) {
	out, err := r.Run(ctx, args...)
	var ge *Error
	if errors.As(err, &ge) {
		return ge.Code, out, nil
	}
	return 0, out, err
}

// String runs git and returns trimmed stdout.
func (r Runner) String(ctx context.Context, args ...string) (string, error) {
	out, err := r.Run(ctx, args...)
	return strings.TrimSpace(string(out)), err
}

// Pipe runs `git first... | git second...` and returns the second's stdout.
func (r Runner) Pipe(ctx context.Context, first, second []string) ([]byte, error) {
	c1, c2 := r.cmd(ctx, first...), r.cmd(ctx, second...)
	pr, pw := io.Pipe()
	c1.Stdout = pw
	c2.Stdin = pr
	var out, e1, e2 bytes.Buffer
	c1.Stderr, c2.Stderr, c2.Stdout = &e1, &e2, &out
	if err := c2.Start(); err != nil {
		return nil, err
	}
	if err := c1.Start(); err != nil {
		_ = pw.Close()
		_ = c2.Wait()
		return nil, err
	}
	err1 := c1.Wait()
	_ = pw.Close()
	err2 := c2.Wait()
	_ = pr.Close()
	if err1 != nil {
		return nil, fmt.Errorf("git %s: %w: %s", strings.Join(first, " "), err1, e1.String())
	}
	if err2 != nil {
		return nil, fmt.Errorf("git %s: %w: %s", strings.Join(second, " "), err2, e2.String())
	}
	return out.Bytes(), nil
}

var verRe = regexp.MustCompile(`(\d+)\.(\d+)(?:\.(\d+))?`)

// ParseVersion extracts major.minor.patch from `git version` output.
func ParseVersion(s string) ([3]int, error) {
	m := verRe.FindStringSubmatch(s)
	if m == nil {
		return [3]int{}, fmt.Errorf("cannot parse git version %q", s)
	}
	var v [3]int
	for i := 0; i < 3; i++ {
		if m[i+1] != "" {
			v[i], _ = strconv.Atoi(m[i+1])
		}
	}
	return v, nil
}

// VersionAtLeast reports whether have >= min.
func VersionAtLeast(have, min [3]int) bool {
	for i := range have {
		if have[i] != min[i] {
			return have[i] > min[i]
		}
	}
	return true
}

// CheckVersion fails when the installed git is older than min (e.g. "2.38.0").
func (r Runner) CheckVersion(ctx context.Context, min string) (string, error) {
	out, err := r.String(ctx, "version")
	if err != nil {
		return "", fmt.Errorf("running git: %w", err)
	}
	have, err := ParseVersion(out)
	if err != nil {
		return out, err
	}
	want, _ := ParseVersion(min)
	if !VersionAtLeast(have, want) {
		return out, fmt.Errorf("git %s is too old: gh-deadhead needs %s or newer", out, min)
	}
	return out, nil
}
