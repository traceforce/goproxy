# traceforce/goproxy

Traceforce's fork of [elazarl/goproxy](https://github.com/elazarl/goproxy): on
branch `traceforce`, an upstream release with a few patches scout needs merged
on top. Upstream releases are merged in, never squashed or rebased, so an
upgrade is one `git merge`.

## Patches

1. **Abort the stream when the upstream body read fails** (`http2.go`,
   `body.go`). On the HTTP/2 MITM path, a failed upstream body read ended the
   stream cleanly, so a cut-off reply looked complete. Now the proxy flushes
   what it has and resets the stream (`RST_STREAM`). Issue
   [elazarl/goproxy#825](https://github.com/elazarl/goproxy/issues/825); upstream
   fix [elazarl/goproxy#826](https://github.com/elazarl/goproxy/pull/826). Ours
   is #826's `body.go` and `http2.go` change verbatim, without its `http.go`
   part (HTTP/1.1 stays upstream's).
2. **Let callers configure the HTTP/2 server** (`proxy.go`, `http2.go`). The
   exported field `HTTP2BaseConfig *http.Server` is passed to `ServeConn` as
   `ServeConnOpts.BaseConfig`: its `ErrorLog`, and its `HTTP2` settings, which
   override the server's. x/net applies its `ReadTimeout` and `WriteTimeout` to
   each stream (`WriteTimeout` resets any longer stream, however active), so
   never pass the proxy's own server. No upstream PR yet; the closest upstream
   issue is the HTTP/2 refactor,
   [elazarl/goproxy#635](https://github.com/elazarl/goproxy/issues/635).
3. **End the stream when an announced trailer never arrives** (`http2.go`). An
   upstream that announces a trailer (`Trailer: X-Foo`) and never sends it
   leaves the key with no values. x/net then waits to write that trailer and
   never ends the HTTP/2 client's stream, so the request hangs. Now the proxy
   drops trailer keys with no values. No upstream issue or PR yet.

HTTP/1.1 code is byte-for-byte upstream's. To check, with `vX.Y.Z` the upstream
release merged last (`v1.9.5` at first):

    git diff vX.Y.Z traceforce -- . ':!*_test.go' ':!TRACEFORCE.md' ':!.github'

## How scout uses it

`go.mod` still says `module github.com/elazarl/goproxy`, so imports do not
change. Scout's `scout-binary/go.mod` keeps `require github.com/elazarl/goproxy
vX.Y.Z` and swaps the source:

    replace github.com/elazarl/goproxy => github.com/traceforce/goproxy vX.Y.Z-tf.N

Scout's Makefiles and CI set `GOPRIVATE=github.com/traceforce` (set it yourself
when you run go by hand), so Go fetches this repository with git, not through
proxy.golang.org.

## Updating to a new upstream release

The `traceforce upstream sync` workflow opens an issue, "Upstream goproxy
vX.Y.Z available", when upstream tags a v1 release that `traceforce` has not
merged (a new major version has a new module path and needs a human). In a
clone of this repository, with the release from the issue:

    tag=vX.Y.Z
    git fetch origin
    git fetch --no-tags https://github.com/elazarl/goproxy.git tag "$tag"
    git switch -C "sync/$tag" origin/traceforce
    git merge --no-ff -m "Merge upstream $tag into traceforce" "$tag"  # fix conflicts, git commit
    go build ./...
    git push origin "sync/$tag"
    gh pr create -R traceforce/goproxy -B traceforce --fill  # a fork's PRs default to elazarl/goproxy

When its Code Check passes, merge the PR with a merge commit, then tag it and
move scout to it:

    git fetch origin && git tag -m "$tag-tf.1" "$tag-tf.1" origin/traceforce && git push origin "$tag-tf.1"
    # in scout-binary/
    export GOPRIVATE=github.com/traceforce  # keeps the fork off proxy.golang.org and sum.golang.org
    go mod edit -require=github.com/elazarl/goproxy@$tag -replace=github.com/elazarl/goproxy=github.com/traceforce/goproxy@$tag-tf.1 && go mod tidy

Do not use GitHub's Sync fork button: it merges upstream's `master`, not a
release.

## Tags

`v<upstream release>-tf.<n>`. Until scout's main branch pins the fork, a fix
moves the current tag (`git tag -f`, `git push -f`); scout then needs `go clean
-modcache`, its two `go.sum` lines for the fork deleted and
`GOPRIVATE=github.com/traceforce go mod tidy`. After that, never move or delete
a pushed tag (Go caches module versions and `go.sum` pins them): cut the next
`n`.

## Dropping a patch

When upstream ships an equivalent of a patch, the upgrade merge usually
conflicts on it or stops building. Resolve only the conflicting hunks in
upstream's favour (`http2.go` also carries patch 2, so do not take upstream's
whole file), delete our copies of anything upstream now adds and our tests it
replaces, and drop the patch from the list above. Patch 1 is #826 verbatim, so
a release with #826 unchanged merges cleanly: drop patch 1 from the list by
hand, and keep `http2_abort_test.go` (#826's tests do not check that each chunk
of a streamed reply is passed on). When no patch is left, set scout's `require`
line to the upstream release, delete the replace line, run `go mod tidy`, and
archive this repository.

## Settings

- `traceforce` is the default branch (schedules run only there); allow only
  merge commits.
- Actions workflow permissions: read. Upstream's `go.yml` (kept unchanged, like
  `.github/dependabot.yml`, which forks ignore) builds and tests PRs with
  upstream's code.
- GitHub disables schedules in public repositories after 60 days without
  activity; the sync workflow re-enables itself each run. No weekly run in the
  Actions tab means it was disabled anyway: enable it there.
