#!/usr/bin/env bash
# Build script used by cli/gh-extension-precompile. Embeds the tag as the version.
set -euo pipefail
platforms=(darwin-amd64 darwin-arm64 linux-386 linux-amd64 linux-arm64 windows-386 windows-amd64 windows-arm64)
mkdir -p dist
for p in "${platforms[@]}"; do
  os="${p%-*}"; arch="${p#*-}"; ext=""
  [ "$os" = windows ] && ext=".exe"
  GOOS="$os" GOARCH="$arch" CGO_ENABLED=0 go build -trimpath \
    -ldflags "-s -w -X github.com/dbowling/gh-deadhead/internal/version.Version=${RELEASE_TAG:-${GITHUB_REF_NAME:-dev}}" \
    -o "dist/${p}${ext}" ./cmd/gh-deadhead
done
