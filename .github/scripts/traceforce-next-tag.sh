#!/usr/bin/env bash
# Prints the release tag for COMMIT (default HEAD), v<upstream>-tf.<n>:
# <upstream> is the newest upstream release merged into COMMIT and <n> is one
# more than the highest n already tagged for it (1 if none). Prints nothing if
# COMMIT or a commit after it already has a -tf tag. With UPSTREAM_URL set it
# first fetches upstream's release tags (a clone of upstream already has them).
#
#   usage: traceforce-next-tag.sh [COMMIT]
set -euo pipefail
# shellcheck source=traceforce-lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/traceforce-lib.sh"

TF_TAG_RE='^v[0-9]+\.[0-9]+\.[0-9]+-tf\.[0-9]+$'

commit=$(git rev-parse --verify "${1:-HEAD}^{commit}")
if [[ -n ${UPSTREAM_URL:-} ]]; then
	fetch_release_tags "$UPSTREAM_URL"
fi
# Done once COMMIT or a later commit has a -tf tag: a late re-run for an older
# push must not give it a higher n than a newer one.
for tag in $(git tag -l 'v*-tf.*' | grep -E "$TF_TAG_RE" || true); do
	if git merge-base --is-ancestor "$commit" "refs/tags/$tag"; then
		exit 0
	fi
done
base=$(merged_release "$commit")
n=0
for tag in $(git tag -l "$base-tf.*" | grep -E "$TF_TAG_RE" || true); do
	if ((10#${tag##*-tf.} > n)); then
		n=$((10#${tag##*-tf.}))
	fi
done
echo "$base-tf.$((n + 1))"
