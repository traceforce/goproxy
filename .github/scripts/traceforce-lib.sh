# Shared by traceforce-upstream-sync.sh and traceforce-next-tag.sh (sourced).
# Upstream tag names are untrusted: none is used before it matches RELEASE_RE.
# shellcheck shell=bash

# v1 only: a new major version has a new module path, so it needs a human.
RELEASE_RE='^v1\.[0-9]+\.[0-9]+$'

# fetch_release_tags URL: fetch upstream's release tags into refs/tags.
fetch_release_tags() {
	local refspecs=() ref tag
	while read -r _ ref; do
		tag=${ref#refs/tags/}
		if [[ $tag =~ $RELEASE_RE ]]; then
			refspecs+=("+refs/tags/$tag:refs/tags/$tag")
		fi
	done < <(git ls-remote --tags --refs "$1")
	if ((${#refspecs[@]} == 0)); then
		echo "no release tags found at $1" >&2
		return 1
	fi
	git fetch --quiet --no-tags "$1" "${refspecs[@]}"
}

sort_versions() {
	sort -t. -k1.2,1n -k2,2n -k3,3n
}

# release_tags: local release tags, oldest first.
release_tags() {
	git tag -l 'v*' | grep -E "$RELEASE_RE" | sort_versions
}

# merged_release REF: the newest release tag that is an ancestor of REF.
merged_release() {
	local tag found=
	for tag in $(release_tags); do
		if git merge-base --is-ancestor "$tag" "$1"; then
			found=$tag
		fi
	done
	if [[ -z $found ]]; then
		echo "no upstream release tag is merged into $1" >&2
		return 1
	fi
	echo "$found"
}

# version_gt A B: whether release A is newer than release B.
version_gt() {
	[[ $1 != "$2" && $(printf '%s\n' "$1" "$2" | sort_versions | tail -n 1) == "$1" ]]
}
