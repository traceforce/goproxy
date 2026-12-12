# traceforce/goproxy

Traceforce's copy of [elazarl/goproxy](https://github.com/elazarl/goproxy): an
upstream release plus a few patches scout needs before upstream ships them. The
`traceforce` branch is the upstream release tag with our patches merged on top.

It works the same as a public GitHub fork or as a private repository with
upstream's history pushed into it; the few differences are called out below.

## Patches

1. **Abort the stream when the upstream body read fails** (`http2.go`). On the
   HTTP/2 MITM path, a failed upstream body read ended the stream cleanly, so a
   cut-off reply looked complete. Now the proxy flushes what it has and resets
   the stream (`RST_STREAM`). Issue
   [elazarl/goproxy#825](https://github.com/elazarl/goproxy/issues/825); upstream
   fix [elazarl/goproxy#826](https://github.com/elazarl/goproxy/pull/826), which
   also covers HTTP/1.1. Ours is the same `http2.go` change; the two helpers
   #826 adds in `body.go` sit at the end of `http2.go` instead.
2. **Let callers configure the HTTP/2 server** (`proxy.go`, `http2.go`). The
   exported fields `HTTP2Server *http2.Server` (default `&http2.Server{}`; nil
   also means defaults) and `HTTP2BaseConfig *http.Server` (passed to
   `ServeConn` as `ServeConnOpts.BaseConfig`) replace the private `h2Server`.
   Use `HTTP2BaseConfig` for `ErrorLog`: x/net applies its `ReadTimeout` and
   `WriteTimeout` to each stream (`WriteTimeout` resets any longer stream,
   however active), so never pass the proxy's own server. No upstream PR yet;
   the closest upstream issue is the HTTP/2 refactor,
   [elazarl/goproxy#635](https://github.com/elazarl/goproxy/issues/635).
3. **End the stream when an announced trailer never arrives** (`http2.go`). An
   upstream that announces a trailer (`Trailer: X-Foo`) and never sends it
   leaves the key with no values. x/net then waits to write that trailer and
   never ends the HTTP/2 client's stream, so the request hangs. Now the proxy
   drops trailer keys with no values. No upstream issue or PR yet.

HTTP/1.1 code is byte-for-byte upstream's. To check, with `vX.Y.Z` the upstream
release merged last (`v1.9.5` at first):

    git diff vX.Y.Z traceforce -- . ':!*_test.go' ':!TRACEFORCE.md' ':!.github'

To offer a patch upstream, open the PR from a branch of a public fork. A public
GitHub fork of this repository can do that directly; a private repository has to
push the branch to a public fork first.

## How scout uses it

`go.mod` still says `module github.com/elazarl/goproxy`, so imports do not
change. Scout's `scout-binary/go.mod` swaps the source:

    replace github.com/elazarl/goproxy => github.com/traceforce/goproxy v1.9.5-tf.1

Set its `require` line to the matching upstream version (`v1.9.5`) and run
`go mod tidy`. Scout sets `GOPRIVATE=github.com/traceforce` (its Makefiles and
CI), so Go fetches this repository with git whether it is public or private. If
it is private, the CI fetch app and developers need read access to it.

## Updating to a new upstream release

Automated: the `traceforce upstream sync` workflow runs weekly (or by hand from
the Actions tab). When upstream has a newer v1 release `vX.Y.Z` (a new major
version needs a human), it merges it into branch `sync/vX.Y.Z`, builds and tests
it, pushes the branch and opens or updates one issue, "Upstream goproxy vX.Y.Z
available", with the results, the new upstream commits, our diff on top of the
release and a link that opens the PR. (The org does not let Actions open PRs,
hence the issue.) Then:

1. Open the PR from the issue's link and check its CI. If a later run re-pushes
   the branch because `traceforce` moved, close and reopen the PR to rerun CI:
   pushes made with `GITHUB_TOKEN` start no workflows.
2. Merge it with a merge commit, not squash or rebase: the scripts find the
   upstream release through the merge.
3. The `traceforce tag` workflow tags the merge `vX.Y.Z-tf.1`.
4. Change the version in scout's replace line to `vX.Y.Z-tf.1`.

When the job cannot push the branch (the merge conflicts with our patches, or
the release changes `.github/workflows`, which `GITHUB_TOKEN` may not push), the
issue says so. Then merge by hand:

    git fetch origin
    git fetch --no-tags https://github.com/elazarl/goproxy.git tag vX.Y.Z
    git switch -C sync/vX.Y.Z origin/traceforce
    git merge --no-ff -m 'Merge upstream vX.Y.Z into traceforce' vX.Y.Z  # fix conflicts, git commit
    go build ./... && go test -race -p 1 -count=1 ./...
    git push --force-with-lease origin sync/vX.Y.Z

and continue at step 1. The job never resets a `sync/` branch holding commits
it did not make. `.github/scripts/traceforce-upstream-sync.sh --test` does the
same merge and tests locally, without pushing or calling `gh`. It merges your
local `traceforce`, so update that first, and it overwrites a local
`sync/vX.Y.Z` branch.

## Cutting a release tag

Tags are `v<upstream>-tf.<n>`: the newest upstream release merged into the
commit, then a counter starting at 1. The `traceforce tag` workflow tags the
newest push to `traceforce` that changes Go code, `go.mod` or `go.sum`, unless
it or a later commit already has a `-tf` tag. A push quickly followed by another
may stay untagged: GitHub cancels a queued run when a newer one queues. By hand:

    git fetch origin --tags
    tag=$(UPSTREAM_URL=https://github.com/elazarl/goproxy.git .github/scripts/traceforce-next-tag.sh origin/traceforce)
    git tag "$tag" origin/traceforce && git push origin "$tag"

Never move or delete a pushed tag (Go caches module versions and scout's
`go.sum` pins them); cut the next one instead.

## Retiring the fork

When upstream ships an equivalent of a patch, the sync merge usually conflicts
on it or stops building. Resolve only the conflicting hunks in upstream's
favour (`http2.go` also carries patch 2, so do not take upstream's whole file),
delete our copies of anything upstream now adds and our tests it replaces, drop
the patch from the list above, then merge and tag as usual. #826 as it stands
merges without conflicts but does not build until `copyResponseBody` and
`abortIncompleteResponse` at the end of `http2.go` are deleted (its `body.go`
defines them). Scout moves to upstream's API if it differs. When no patch is
left, delete the replace line in scout, set the `require` line to the upstream
release, run `go mod tidy`, and archive this repository.

## Setup and automation notes

- Make `traceforce` the default branch (scheduled workflows only run there) and
  allow only merge commits (turn off squash and rebase merging).
- Set Settings > Actions > General > Workflow permissions to "Read repository
  contents and packages permissions". A new repository takes the org's default,
  read and write, and upstream's `go.yml` sets no permissions of its own; our
  workflows set theirs per job.
- Optional: a tag ruleset on `v*` that restricts updates and deletions (not
  creations) enforces the rule above about pushed tags; the tag workflow only
  creates tags.
- A public GitHub fork starts with Actions and Issues off and its scheduled
  workflows disabled. Turn on Actions and Issues, open `traceforce upstream
  sync` in the Actions tab and click Enable workflow (or `gh workflow enable
  traceforce-upstream-sync.yml -R traceforce/goproxy`), then run it once by
  hand. Do not use the Sync fork button (it merges upstream's `master`, not a
  release), and open PRs from the issue's link: the fork's PR pages default the
  base repository to elazarl/goproxy. A private repository has none of this.
- Upstream's `.github/workflows/go.yml` (build, test and lint on pull requests,
  so it checks sync PRs) and `.github/FUNDING.yml` are kept unchanged.
  `.github/dependabot.yml` is removed: in a repository that is not a fork it
  would open daily dependency PRs that move `go.mod` away from upstream (forks
  ignore it). If the org requires SHA-pinned actions, `go.yml` (pinned by tag)
  will not start; disable it in the Actions tab rather than edit it.
- Our workflows pin actions to commit SHAs (bump them by hand), give each job
  only the permissions it needs and use no secret but `GITHUB_TOKEN`.
  Upstream's code runs in the sync workflow's read-only `check` job and in
  `go.yml` on sync PRs, which is read-only once the default above is set. The
  sync workflow's `publish` job, which pushes and writes the issue, redoes
  check's merge with git and runs no upstream code. No job with write access
  restores an Actions cache, which upstream's code could poison.
- GitHub disables scheduled workflows in public repositories after 60 days
  without repository activity. The sync workflow's `keepalive` job calls the
  enable-workflow REST API on its own workflow at every run. GitHub documents
  the rule and the API, but not that enabling an enabled workflow restarts the
  60 days, so this may not keep it alive. We chose it over dummy commits, which
  would clutter the fork's history. In a public repository, no weekly run in the
  Actions tab, or an upstream release with no issue, means the workflow was
  disabled: re-enable it there. In a private repository the rule does not apply
  and the call does nothing.
