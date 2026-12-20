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
