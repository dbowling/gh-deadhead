#!/usr/bin/env bash
# Prints the next release tag (e.g. v0.2.1) from conventional commits since the
# last v* tag, or nothing when there is nothing to release.
#   breaking (type! or BREAKING CHANGE) -> major (minor while < 1.0.0)
#   feat                                -> minor
#   fix, deps, anything unrecognised    -> patch
#   only docs, ci, chore, test, style   -> no release
set -euo pipefail
last=$(git describe --tags --abbrev=0 --match 'v[0-9]*' 2>/dev/null || true)
if [ -z "$last" ]; then
  echo "v0.1.0"
  exit 0
fi
if [ "$(git rev-list -n1 "$last")" = "$(git rev-parse HEAD)" ]; then
  exit 0
fi
IFS=. read -r major minor patch <<<"${last#v}"
bump=none
while IFS= read -r subject; do
  [ -z "$subject" ] && continue
  case "$subject" in
    *BREAKING\ CHANGE*|*[a-z\)]\!:*) level=major ;;
    feat:*|feat\(*) level=minor ;;
    docs:*|docs\(*|ci:*|ci\(*|chore:*|chore\(*|test:*|test\(*|style:*|style\(*) level=none ;;
    *) level=patch ;;
  esac
  case "$level:$bump" in
    major:*) bump=major ;;
    minor:none|minor:patch) bump=minor ;;
    patch:none) bump=patch ;;
  esac
done < <(git log --format='%s%n%b' "$last"..HEAD)
case "$bump" in
  none) exit 0 ;;
  major) if [ "$major" = 0 ]; then echo "v0.$((minor + 1)).0"; else echo "v$((major + 1)).0.0"; fi ;;
  minor) echo "v$major.$((minor + 1)).0" ;;
  patch) echo "v$major.$minor.$((patch + 1))" ;;
esac
