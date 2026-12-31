#!/usr/bin/env bash
# Tag this commit of the default branch as VERSION. Run by the "Cut release"
# workflow. Everything is checked before the tag exists, and any doubt refuses.
set -euo pipefail

: "${VERSION:?}" "${GITHUB_REPOSITORY:?}" "${GITHUB_SHA:?}" "${GITHUB_REF:?}" "${DEFAULT_BRANCH:?}"
api() { gh api "repos/$GITHUB_REPOSITORY/$1" "${@:2}"; }
refuse() { echo "::error::Not released: $*"; exit 1; }
short=${GITHUB_SHA:0:8}

[[ $VERSION =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || refuse "the version has to look like v1.2.3"
[[ $GITHUB_REF == "refs/heads/$DEFAULT_BRANCH" ]] || refuse "run this on $DEFAULT_BRANCH"

# Re-running an old run keeps its commit, which the branch may have left behind.
newest=$(api "git/ref/heads/$DEFAULT_BRANCH" --jq .object.sha)
[[ $newest == "$GITHUB_SHA" ]] || refuse "$DEFAULT_BRANCH has moved on from $short. Start a new run instead of re-running this one"

tags=$(api git/matching-refs/tags/v --paginate --jq '.[].ref | ltrimstr("refs/tags/")')
grep -qxF "$VERSION" <<<"$tags" && refuse "$VERSION exists already. Type the next version"
latest=$( (grep -xE 'v[0-9]+\.[0-9]+\.[0-9]+' <<<"$tags" || true) | sort -V | tail -1)
[[ $(printf '%s\n' "$latest" "$VERSION" | sort -V | tail -1) == "$VERSION" ]] || refuse "$VERSION is older than $latest"

ci=$(api "actions/workflows/ci.yml/runs?head_sha=$GITHUB_SHA&branch=$DEFAULT_BRANCH&event=push&per_page=100" \
  --jq '.workflow_runs | max_by(.id) | if . == null then "missing" else (.conclusion // .status) end')
[[ $ci == success ]] || refuse "CI on $short is not green ($ci)"

api git/refs -f "ref=refs/tags/$VERSION" -f "sha=$GITHUB_SHA" >/dev/null
echo "Tagged $short as $VERSION."
echo "It is released: go get github.com/djtouchette/recon@$VERSION"
