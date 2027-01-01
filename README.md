# gh-deadhead

A [`gh`](https://cli.github.com) extension that safely prunes local git branches
that are already merged. Named after deadheading a plant: cutting off spent blooms.

![Demo: browse branches, view a diff, delete the merged ones, then undo one](docs/images/demo.gif)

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
gh deadhead                 # browse branches in a terminal UI
gh deadhead prune --dry-run # show what would be deleted
gh deadhead prune           # delete proven-merged branches (asks first)
gh deadhead undo            # list deleted branches
gh deadhead list            # classify local branches with evidence
gh deadhead list --json     # same, machine-readable
```

![gh deadhead list: local branches grouped by whether they are merged, with the evidence for each](docs/images/list.png)

Output is colored on a terminal and plain when piped. `NO_COLOR` or
`CLICOLOR=0` turns color off; `CLICOLOR_FORCE=1` keeps it on in a pipe.

Flags: `--base`, `--remote-name`, `--no-fetch`, `--no-github`, `--refresh`,
`--confidence safe|behind-remote|risky`.

Branches are compared against the remote-tracking base (for example
`origin/main`), never local `main`. Startup fetches only the base branch
(`git fetch <remote> <base>`, no `--prune`) unless `--no-fetch` is given.

Exit codes: `0` success, `1` runtime error, `2` usage error, `3` nothing
deleted because it was not confirmed (or there was no terminal and no `--yes`),
`4` some branches could not be deleted.

### Terminal UI

Three tabs (Clearly merged, Probably merged, Not in main) with a branch list on
the left and details and changed files on the right.

![The terminal UI: branch list on the left, pull request, proof and changed files on the right](docs/images/ui.png)

Proven-merged branches start out selected; blocked ones cannot be selected.

![Close-up of the tabs, with selected and blocked branches](docs/images/ui-selection.png)

| Key | Action |
| --- | --- |
| `up`/`down`, `j`/`k` | move |
| `tab`, `1` `2` `3` | switch group |
| `space` / `a` | select one / all at or above the threshold |
| `c` | confidence threshold picker |
| `s` / `/` | sort by level, name, age / filter by name |
| `o` | open the pull request in a browser |
| `d` | delete the selected branches, after a confirmation screen (`y` to delete) |
| `enter` | focus files, then open a file's diff (`b` toggles vs base now / vs merge-base, `esc` goes back) |
| `?` / `q` | help / quit |

Protecting branches is not available yet.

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

## Deleting and undo

`gh deadhead prune` takes `--confidence`, `--dry-run`, `--yes`, `--remote`,
`--remote-name`, `--base`, `--no-fetch`, `--no-github` and `--refresh`. Branches
that are "Not in main" or blocked are never deleted.

Just before deleting, each branch is checked again: it must still be at the
analyzed commit, not be checked out (except in the clean, unlocked linked
worktree shown in the confirmation), and the base must not have been rewritten.
Worktrees are removed with `git worktree remove`, never `--force`. **Removing a
worktree also deletes its ignored files** (such as `.env`); the confirmation
counts them, and undo cannot bring them back.

Every deletion first saves the tip under `refs/gh-deadhead/trash/` and logs it
in `<git-common-dir>/gh-deadhead/undo.jsonl`. These refs show up in
`git log --all`, and keep the commits alive.

```bash
gh deadhead undo              # list, newest first
gh deadhead undo feat/login   # restore a branch and its upstream settings
gh deadhead undo --purge      # drop entries older than 90 days (--days N)
```

### Remote branches

Deleting remote branches is opt-in for each batch: `prune --remote`, or `r` on
the TUI confirmation screen, and it is confirmed separately (`--yes` answers
both). A remote branch is only deleted after its local branch was, and only when:

- the remote tip itself meets the confidence threshold,
- no open PR uses it as its head or base (deleting a base closes stacked PRs),
- no ruleset or branch protection forbids deleting it (if that cannot be
  determined, it is kept), and it is not the default branch,
- the remote pushes to the same URL it fetches from.

The delete is `git push --force-with-lease=refs/heads/<name>:<sha> <remote>
:refs/heads/<name>`, so a newer push makes the server refuse it. It runs your
`pre-push` hook. `gh deadhead undo --remote <name>` pushes a deleted remote branch
back, only if no branch of that name exists by then.

Undo does not recreate removed worktrees; it prints the command to do so.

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

## Age and stale branches

The list shows each branch's age from its last commit; `s` in the UI and
`list --sort name|age|level` reorder it. With `--stale 90d` (or the `stale`
setting; units `h`, `d`, `w`, `mo`, `y`) unmerged branches untouched that long
are marked with `*`, `t` in the UI shows only those, and `list --stale-only`
prints only those. Stale is information: it never selects or deletes anything.

## Stashes

```bash
gh deadhead stash
```

Browse every stash: date, branch, message and files, with staged, unstaged and
untracked changes shown separately. Flags show when the branch is deleted or
prunable, the stash was made on the base, it is an autostash, or every tracked
change is a file version the base has had (untracked files are not compared).
Nothing is preselected. Keys: space select, enter files and diff, `s` sort by
date or branch, `g` group, `d` drop (asks first).

```bash
gh deadhead stash list
```

![gh deadhead stash list: each stash with its branch, message and flags](docs/images/stash-list.png)

```bash
gh deadhead stash list --json
```

```bash
gh deadhead stash show --diff 0
```

```bash
gh deadhead stash drop --dry-run 0 1
```

`drop` takes list numbers or commit IDs, finds each stash again by commit ID when
it drops it, and saves it first: `gh deadhead undo` lists it and
`gh deadhead undo stash:<id>` puts it back at the top of the stash list.

## Configuration

```bash
gh deadhead config init
```

This writes a commented `.gh-deadhead.yml` at the repository root; `--global`
writes `~/.gh-deadhead.yml`, `--stdout` prints it, and an existing file is only
replaced with `--force`. A single value comes from the first of: flag,
environment, repository file, home file. Protect lists from all of them are
combined.

| Key | Environment | Default |
| --- | --- | --- |
| `base` | `GH_DEADHEAD_BASE` | GitHub default branch |
| `remote` | `GH_DEADHEAD_REMOTE` | `origin` |
| `confidence` | `GH_DEADHEAD_CONFIDENCE` | `safe` |
| `fetch` | `GH_DEADHEAD_FETCH` | `true` |
| `protect` | `GH_DEADHEAD_PROTECT` (comma separated) | none |
| `respect_tower_pins` | `GH_DEADHEAD_RESPECT_TOWER_PINS` | `true` |
| `undo_retention_days` | `GH_DEADHEAD_UNDO_RETENTION_DAYS` | `90` |
| `icons` | `GH_DEADHEAD_ICONS` | `auto` |
| `pager` | `GH_DEADHEAD_PAGER` | `false` |
| `stale` (such as `90d`) | `GH_DEADHEAD_STALE` | off |

```yaml
protect:
  - pattern: release/*
    comment: long-lived release branches
```

In a pattern `*` matches any characters, slashes included. `--protect <glob>`
can be repeated. A rule matches the local or the remote branch name. Branches
pinned in Git Tower (`branch.<name>.gtpinned`) are protected too. A config file
with an unknown key or a bad pattern is an error, so a typo cannot silently drop
a protection.

A committed `.gh-deadhead.yml` applies to everyone who clones the repository,
including its `confidence`. Press `p` in the UI to protect a branch; comments in
the file are kept, and if the file is new you are offered to ignore it.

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
