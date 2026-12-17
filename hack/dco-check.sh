#!/usr/bin/env bash
# Checks that every non-merge commit in BASE..HEAD carries a Signed-off-by line with its author's address
# (Developer Certificate of Origin, https://developercertificate.org/).
# usage: hack/dco-check.sh <base> <head>
set -euo pipefail
base=${1:?base commit}
head=${2:-HEAD}
bad=0
while read -r sha; do
  name=$(git show -s --format='%an' "$sha")
  email=$(git show -s --format='%ae' "$sha")
  case "$name" in *"[bot]") continue ;; esac # automation (dependency updates) cannot certify anything
  if ! git show -s --format='%(trailers:key=Signed-off-by,valueonly)' "$sha" | grep -qiF -- "<$email>"; then
    echo "missing 'Signed-off-by: $name <$email>' in $(git show -s --format='%h %s' "$sha")"
    bad=1
  fi
done < <(git rev-list --no-merges "$base..$head")
if [ "$bad" -ne 0 ]; then
  echo
  echo "Sign off your commits: git rebase --signoff $base && git push --force-with-lease"
  exit 1
fi
echo "DCO: all commits in $base..$head are signed off"
