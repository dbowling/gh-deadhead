# gh-deadhead

A [`gh`](https://cli.github.com) extension that safely prunes local git branches
that are already merged. Named after deadheading a plant: cutting off spent blooms.

> Status: early development. Run `gh deadhead --version` to check the install.

## Install

```bash
gh extension install dbowling/gh-deadhead
```

Upgrade and remove:

```bash
gh extension upgrade deadhead
gh extension remove deadhead
```

## Requirements

- `git` 2.38 or newer (needs `git merge-tree --write-tree`)
- `gh` authenticated for GitHub features

## Usage

```bash
gh deadhead                 # browse branches in a terminal UI (read-only for now)
gh deadhead list            # classify local branches with evidence
gh deadhead list --json     # same, machine-readable
```

Flags: `--base`, `--remote`, `--no-fetch`, `--no-github`, `--refresh`,
`--confidence safe|behind-remote|risky`.

Branches are compared against the remote-tracking base (for example
`origin/main`), never local `main`. Startup fetches only the base branch
(`git fetch <remote> <base>`, no `--prune`) unless `--no-fetch` is given.

Exit codes: `0` success, `1` runtime error, `2` usage error.

### Terminal UI

Three tabs (Clearly merged, Probably merged, Not in main) with a branch list on
the left and details and changed files on the right.

| Key | Action |
| --- | --- |
| `up`/`down`, `j`/`k` | move |
| `tab`, `1` `2` `3` | switch group |
| `space` / `a` | select one / all at or above the threshold |
| `c` | confidence threshold picker |
| `s` / `/` | sort by level, name, age / filter by name |
| `o` | open the pull request in a browser |
| `enter` | focus files, then open a file's diff (`b` toggles vs base now / vs merge-base, `esc` goes back) |
| `?` / `q` | help / quit |

Deleting and protecting branches are not available yet.

Icons are auto-detected: Nerd Font or Powerline glyphs when such a font is
installed, else Unicode, else ASCII (non-UTF-8 locale or `TERM=dumb`).
Detection cannot tell whether your terminal uses that font, so override it with
`--icons auto|nerd|unicode|ascii` or `GH_DEADHEAD_ICONS`.

### How a branch is judged merged

| Level | Evidence (any one) |
| --- | --- |
| Safe | tip is an ancestor of base; every commit is in base by patch-id (rebase merge, cherry-pick); the branch diff has the same stable patch-id as one base commit (squash merge); merging the tip into base changes nothing (`git merge-tree --write-tree`) |
| Behind Remote | the local tip is behind the remote branch, and that remote tip is proven merged |
| Risky | no commit proof, but every changed file's version exists in base history at that path |

With GitHub access (the `gh` login), pull request data adds evidence:

| Level | Pull request evidence |
| --- | --- |
| Safe | a merged PR's head is exactly the local tip |
| Behind Remote | the tip is one of a merged PR's commits, but the PR head moved past it |
| Risky | the tip was force-pushed over in a merged PR |

A PR merged into another branch (a stacked PR) counts only if that work then
reached the base; the branch takes the weaker of the two levels. Open, draft
and closed-unmerged PRs, and commits made after a merge, are "Not in main".
Only your local branch names (and their upstream names) are queried. Results are
cached in `<git-common-dir>/gh-deadhead/` for 15 minutes (`--refresh` to skip).
If GitHub is unreachable, the tool falls back to git evidence and says so. The
default base is the repository's default branch on GitHub.

Anything else is "Not in main" and is never preselected. Each changed file is
marked `=` (same as base now), `~` (this version was in base, base changed it
later) or `!` (this version never existed in base).

`git merge-tree --write-tree` writes unreachable objects (never refs); `git gc`
removes them.

## Safety model

Every git operation is read-only until you confirm a deletion, and branches are
only deleted after the tool's own proof checks pass. Nothing is merged or
pushed on your behalf.

## Development

```bash
go vet ./...
go test -race ./...
```

## Dependency Updates (Renovate)

Dependencies are kept current by [Renovate](https://docs.renovatebot.com)
(`renovate.json`). Renovate merges its own PRs once CI passes, after a
three-day release-age delay. The Renovate GitHub App must be installed on the
repository for this to run.

## Releases

Releases are automatic. When CI passes on `main`, the `release` workflow picks
the next version from conventional commits since the last tag (`feat:` minor,
`fix:` and anything else patch, `type!:` or `BREAKING CHANGE` major, minor
while below 1.0), pushes the tag, and publishes precompiled binaries with
`cli/gh-extension-precompile`.

Commits that are only `docs:`, `ci:`, `chore:`,
`test:` or `style:` do not release. The first release is `v0.1.0`. Pushing a
`v*` tag by hand also works.

Releases are built by `cli/gh-extension-precompile` when a `v*` tag is pushed.

## License

MIT
