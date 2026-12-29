#!/bin/sh
# Bring main up to a newer upstream Gitea release.
#
#   bananagit/scripts/sync-upstream.sh            # the newest Gitea release
#   bananagit/scripts/sync-upstream.sh v28.4.0    # a specific upstream tag
#
# This repository does not carry Gitea's history, to stay small. The script
# fetches only the two upstream releases involved (the one main is based on,
# named in bananagit/UPSTREAM_VERSION, and the new one), applies the
# difference between them to main with a three-way merge and commits it.
# Files we replace entirely (listed in bananagit/OURS: Gitea's CI workflows,
# the README, the logo) are left out, so they never conflict. The files that pin dependencies are Gitea's; between its
# releases we raise a version there when it has a known vulnerability. Where that conflicts, the new release's own set is
# taken as a whole. Prints the upstream tag it applied, or nothing when main is
# already there. On conflicts it stops with the conflicts marked and names the
# files: resolve them (ours are in the few files listed in bananagit/README.md), then
# `git add -A && git commit`. Nothing is pushed and no release is tagged.
set -eu
cd "$(git rev-parse --show-toplevel)"
PINS="go.mod go.sum package.json pnpm-lock.yaml pnpm-workspace.yaml"
UPSTREAM=${BANANAGIT_UPSTREAM:-https://github.com/go-gitea/gitea.git}
test -z "$(git status --porcelain)" || { echo "Commit your changes first." >&2; exit 1; }
current=$(cat bananagit/UPSTREAM_VERSION)
# Releases only (vX.Y.Z, no -rc or -dev), newest by version whatever the
# series: Gitea went from v1.27 to v28, and sort -V orders those correctly.
target=${1:-$(git ls-remote --tags --refs "$UPSTREAM" | sed 's|.*refs/tags/||' \
  | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' | sort -V | tail -1)}
test -n "$target" || { echo "Could not read the release tags of $UPSTREAM." >&2; exit 1; }
if [ "$target" = "$current" ]; then
  exit 0
fi
if [ "$(printf '%s\n' "$current" "$target" | sort -V | tail -1)" != "$target" ]; then
  echo "$target is older than $current, which main is based on." >&2
  exit 1
fi
git fetch --quiet --no-tags --depth 1 "$UPSTREAM" \
  "+refs/tags/$current:refs/bananagit/old" "+refs/tags/$target:refs/bananagit/new"
cleanup() { git update-ref -d refs/bananagit/old; git update-ref -d refs/bananagit/new; }
trap cleanup EXIT
set --
while read -r path; do
  case $path in ''|'#'*) ;; *) set -- "$@" ":(exclude)$path" ;; esac
done < bananagit/OURS
echo "$target" > bananagit/UPSTREAM_VERSION
git add bananagit/UPSTREAM_VERSION
applied=yes note=
if ! git diff --binary refs/bananagit/old refs/bananagit/new -- . "$@" | git apply --quiet --3way --index >&2; then
  conflicts=$(git diff --name-only --diff-filter=U)
  test -n "$conflicts" || applied=  # not a conflict: nothing was applied
  for file in $PINS; do
    if printf '%s\n' "$conflicts" | grep -qxF "$file"; then
      # shellcheck disable=SC2086 # a list of files
      git checkout --quiet refs/bananagit/new -- $PINS
      note="Dependency versions are those of Gitea $target: the ones raised here since $current gave way."
      echo "$note Check them: pnpm audit --prod, govulncheck." >&2
      break
    fi
  done
  test -z "$(git diff --name-only --diff-filter=U)" || applied=
fi
if [ -z "$applied" ]; then
  echo "Conflicts applying Gitea $target in:" >&2
  git diff --name-only --diff-filter=U >&2
  echo "Resolve them, then git add -A && git commit -m 'Update to Gitea $target'." >&2
  exit 1
fi
git commit --quiet -m "Update to Gitea $target

Applied the difference between upstream tags $current and $target.${note:+
$note}"
echo "$target"
