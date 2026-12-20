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

Releases are built by `cli/gh-extension-precompile` when a `v*` tag is pushed.

## License

MIT
