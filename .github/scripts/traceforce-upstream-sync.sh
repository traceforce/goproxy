#!/usr/bin/env bash
# Merges the newest upstream goproxy release into branch sync/<tag> and reports
# on it in one issue per release. See TRACEFORCE.md.
#
#   usage: traceforce-upstream-sync.sh [--test] [--publish]
#   --test     build and test the merge
#   --publish  push sync/<tag> and open or update the issue (needs gh, GH_TOKEN)
#
# Without --publish nothing leaves this clone: the issue is printed instead.
# The merge happens in a temporary worktree, so the current checkout is left
# alone. Env: UPSTREAM_URL, BASE_BRANCH (traceforce), TF_REPO (owner/name),
# SYNC_TAG (merge this release instead of the newest), BASE_COMMIT (merge this
# commit of BASE_BRANCH instead of its tip), BUILD_RESULT and TEST_RESULT
# (results of an earlier --test run of that tag and commit, used by --publish).
set -euo pipefail
# shellcheck source=traceforce-lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/traceforce-lib.sh"

upstream_url=${UPSTREAM_URL:-https://github.com/elazarl/goproxy.git}
base=${BASE_BRANCH:-traceforce}
repo=${TF_REPO:-${GITHUB_REPOSITORY:-traceforce/goproxy}}
web=${GITHUB_SERVER_URL:-https://github.com}/$repo
bot_email=${GIT_COMMITTER_EMAIL:-$(git config user.email || true)}
run_tests=false publish=false
for arg in "$@"; do
	case $arg in
	--test) run_tests=true ;;
	--publish) publish=true ;;
	*)
		echo "usage: $0 [--test] [--publish]" >&2
		exit 2
		;;
	esac
done

output() {
	if [[ -n ${GITHUB_OUTPUT:-} ]]; then
		echo "$1" >>"$GITHUB_OUTPUT"
	fi
}
# Untrusted text (commit subjects, test and git output) goes in a code block
# it cannot close.
fenced() {
	echo '```'
	tr '`' "'"
	echo '```'
}
result() {
	case $1 in
	passed | failed) echo "$1" ;;
	*) echo "not run" ;;
	esac
}

fetch_release_tags "$upstream_url"
base_commit=$(git rev-parse --verify "$base^{commit}")
if [[ -n ${BASE_COMMIT:-} ]]; then
	# From the check job, which ran upstream's code: only a commit on $base.
	if ! [[ $BASE_COMMIT =~ ^[0-9a-f]{40}$ ]] || ! git merge-base --is-ancestor "$BASE_COMMIT" "$base_commit"; then
		echo "not a commit on $base: $BASE_COMMIT" >&2
		exit 1
	fi
	base_commit=$BASE_COMMIT
fi
latest=$(release_tags | tail -n 1)
merged=$(merged_release "$base_commit")
tag=${SYNC_TAG:-$latest}
if ! [[ $tag =~ $RELEASE_RE ]] || ! git rev-parse -q --verify "refs/tags/$tag^{commit}" >/dev/null; then
	echo "not an upstream release: $tag" >&2
	exit 1
fi
if ! version_gt "$tag" "$merged"; then
	echo "$base is on $merged and upstream's newest release is $latest: nothing to do."
	output "tag="
	exit 0
fi
branch=sync/$tag
title="Upstream goproxy $tag available"
echo "Merging upstream $tag into $branch (from $base, which is on $merged)."

work=$(mktemp -d)
log=$(mktemp)
body=$(mktemp)
trap 'git worktree remove --force "$work" >/dev/null 2>&1 || true; rm -rf "$work" "$log" "$body"' EXIT
git worktree add --quiet --detach "$work" "$base_commit"

merge=clean conflicted=
if ! git -C "$work" merge --no-ff --no-edit -m "Merge upstream $tag into $base" "refs/tags/$tag" >"$log" 2>&1; then
	conflicted=$(git -C "$work" diff --name-only --diff-filter=U)
	if [[ -z $conflicted ]]; then
		cat "$log" >&2
		exit 1
	fi
	git -C "$work" merge --abort
	merge=conflict
else
	git branch --force "$branch" "$(git -C "$work" rev-parse HEAD)"
fi

build=$(result "${BUILD_RESULT:-}") tests=$(result "${TEST_RESULT:-}")
if $run_tests; then
	build="not run" tests="not run"
	if [[ $merge == clean ]]; then
		if (cd "$work" && go build ./...) 2>&1 | tee -a "$log"; then build=passed; else build=failed; fi
	fi
	if [[ $build == passed ]]; then
		if (cd "$work" && go test -race -p 1 -count=1 ./...) 2>&1 | tee -a "$log"; then tests=passed; else tests=failed; fi
	fi
fi
output "tag=$tag"
output "base_commit=$base_commit"
output "build=$build"
output "tests=$tests"

# What is on GitHub already: current (merges this base and tag), foreign (has
# commits this job did not make: never reset those), stale, or missing.
remote=refs/remotes/origin/$branch
state=missing
if git rev-parse -q --verify "$remote" >/dev/null; then
	if [[ $(git rev-parse "$remote^1" "$remote^2" 2>/dev/null || true) == "$(git rev-parse "$base_commit" "refs/tags/$tag^{commit}")" ]]; then
		state=current
	elif git log --format=%ce "$remote" --not "$base" "refs/tags/$tag" | grep -vxF "$bot_email" >/dev/null; then
		state=foreign
	else
		state=stale
	fi
fi
push="not pushed: local run"
if $publish; then
	case $state:$merge in
	current:*) push="already on GitHub" ;;
	foreign:*) push="left as is: it has commits this job did not make" ;;
	*:conflict) push="not pushed: the merge has conflicts" ;;
	*)
		expect=$(git rev-parse -q --verify "$remote" || true)
		if git push --force-with-lease="refs/heads/$branch:$expect" origin "refs/heads/$branch:refs/heads/$branch" >>"$log" 2>&1; then
			push=pushed
		else
			push=failed
		fi
		;;
	esac
fi
# A branch someone pushed (current after a conflict, or foreign) needs no hand
# merge, and this job's results are not for it.
hand_merge=false
if [[ $merge == conflict || $push == failed ]] && [[ $state != current && $state != foreign ]]; then
	hand_merge=true
fi

{
	echo "Upstream goproxy \`$tag\` is out; \`$base\` is on \`$merged\`."
	echo
	if [[ $merge == clean ]]; then
		echo "- Merge into \`$branch\`: clean"
	elif $hand_merge; then
		echo "- Merge into \`$branch\`: **conflicts** (files below)"
	else
		echo "- Merge into \`$branch\`: **conflicts**"
	fi
	echo "- \`go build ./...\`: $build"
	echo "- \`go test -race -p 1 -count=1 ./...\`: $tests"
	echo "- Branch \`$branch\`: $push"
	if [[ $state == foreign || ($state == current && $merge == conflict) ]]; then
		echo "- The branch on GitHub was pushed by hand: see the PR's CI for its build and test."
	fi
	if [[ -n ${GITHUB_RUN_ID:-} ]]; then
		echo "- Logs: $web/actions/runs/$GITHUB_RUN_ID"
	fi
	echo
	echo "Open the PR: $web/compare/$base...$branch?expand=1"
	echo
	echo "### Remaining steps"
	echo
	n=1
	if $hand_merge; then
		echo "$n. Merge by hand and push the branch (below)."
		n=$((n + 1))
	fi
	if [[ $state == stale && $push == pushed ]]; then
		echo "$n. Open the PR with the link above and check its CI. This run replaced the branch, and pushes made with \`GITHUB_TOKEN\` start no CI: if the PR is already open, close and reopen it."
	else
		echo "$n. Open the PR with the link above and check its CI."
	fi
	echo "$((n + 1)). Merge it with a merge commit, not squash or rebase: the automation finds upstream releases through the merge."
	echo "$((n + 2)). The tag workflow then tags the merge \`$tag-tf.1\`."
	echo "$((n + 3)). In scout, change the replace line to \`github.com/traceforce/goproxy $tag-tf.1\` and run \`go mod tidy\`."
	if $hand_merge && [[ $merge == conflict ]]; then
		echo
		echo "### Conflicts"
		echo
		echo "$conflicted" | fenced
	fi
	if [[ $push == failed ]]; then
		echo
		echo "### Push failed"
		echo
		grep -iE 'rejected|refusing|error|fatal' "$log" | tail -n 20 | fenced || true
		if [[ -n $(git diff --name-only "$base_commit" "$branch" -- .github/workflows) ]]; then
			echo
			echo "This release changes files under \`.github/workflows\`, which GitHub does not let \`GITHUB_TOKEN\` push."
		fi
	fi
	if $hand_merge; then
		echo
		echo "### Merge by hand"
		echo
		echo '```sh'
		echo "git fetch origin"
		echo "git fetch --no-tags $upstream_url tag $tag"
		echo "git switch -C $branch origin/$base"
		echo "git merge --no-ff -m 'Merge upstream $tag into $base' $tag  # fix conflicts, then git commit"
		echo "go build ./... && go test -race -p 1 -count=1 ./..."
		echo "git push --force-with-lease origin $branch"
		echo '```'
	fi
	echo
	echo "### Upstream commits since \`$merged\`"
	echo
	git log --oneline --max-count=200 "refs/tags/$merged..refs/tags/$tag" | fenced
	if [[ $merge == clean ]]; then
		echo
		echo "### Our changes on top of \`$tag\` (\`git diff --stat $tag $branch\`)"
		echo
		git diff --stat "refs/tags/$tag" "refs/heads/$branch" | fenced
	fi
} >"$body"

if [[ -n ${GITHUB_STEP_SUMMARY:-} ]]; then
	cat "$body" >>"$GITHUB_STEP_SUMMARY"
fi
if $publish; then
	number=$(gh issue list --repo "$repo" --state all --limit 1000 --json number,title \
		--jq "first(.[] | select(.title == \"$title\") | .number)")
	if [[ -n $number ]]; then
		gh issue edit "$number" --repo "$repo" --body-file "$body" >/dev/null
		echo "Updated issue #$number: $title"
	else
		gh issue create --repo "$repo" --title "$title" --body-file "$body"
	fi
else
	echo "Local run: not pushing $branch and not calling gh. The issue would be:"
	echo "# $title"
	cat "$body"
fi
if [[ $push == failed ]]; then
	exit 1
fi
