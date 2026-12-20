# Linting

Explanation and reference page. What runs on every change, with which settings, and what to do with a finding.

`golangci-lint` runs on every pull request and every push to `main` (`.github/workflows/go-checks.yml`, the shared workflow of zystem/ci), with the linters named in `.golangci.yml`. The list is explicit: a linter that is not named does not run, and none is dropped or loosened to get green.

| Linter | What it finds | Setting |
|---|---|---|
| `govet` | what the compiler allows and is wrong (formats, copies of locks, shadowing of results) | the default checks |
| `staticcheck` | bugs, simplifications and style (with the `QF` quick fixes) | all checks |
| `ineffassign` | an assignment whose value is never read | |
| `errcheck` | an error that is dropped | the default; a drop that is meant is written `_ = f()` |
| `gocyclo` | a function that has too many paths | **30**, the default of the tool |
| `misspell` | words that are spelled wrong in comments and strings | |
| `unused` | code that nothing calls | |
| `gosec` | common weaknesses; tests are read too | all rules |
| `gofmt` | a file that is not formatted | |

`ci.yml` also runs `staticcheck` and `gosec` by themselves (the `gosec` there does not read tests); the run of `golangci-lint` shows everything at once.

## The threshold of `gocyclo`

It is 30, the default of `golangci-lint`. At 15, the figure of the Go Report Card, 97 functions are above it (37 in the program and 60 in tests). The 19 functions that were above 30 on 2026-12-16 were split; the others stay, and a later change may lower the threshold when they are split too. The threshold is not raised to get a change through.

## What to do with a finding

Mend the code. A dropped error is handled, or written `_ =` when nothing can be done about it and a reason is clear from the line (the close of a file that was only read). A function that is too long is split into functions that each do one thing.
A `//nolint:<linter> // <reason>` is allowed only with the reason written after it, and only where the code is right and the rule does not fit: in tests, the paths and addresses that the test makes itself (`G304`, `G204`, `G703`, `G704`), the modes of a directory that a test makes read-only (`G302`),
MD5 as the ETag of S3 (`G401`, `G501`), the keys of the documentation of AWS (`G101`), and a TLS version that is old on purpose (`G402`). Nothing is added to a list of exceptions in the settings. A finding is never made to go away by a lower threshold or a shorter list of linters.

## What was run

2026-12-16, on the machine of the maintainer, `golangci-lint` v2.16.0 built with Go 1.26.12: the first run (the output cut to 50 findings per linter, as the tool does by default) showed 149; with the cut lifted, `gosec` alone showed 106 and `gocyclo` 97 at the threshold 15; the final run reports 0 findings. The tests of the whole module (`go test ./...` on a cluster of three rqlite nodes), the process test of a killed leader (`BLOBGATE_DOCKER_TESTS=1`) and 60 seconds of `FuzzStoreBody` pass after the changes. **Not run:** the workflow in GitHub (its first run is the pull request that adds it); the tests that need Docker and the real servers (`TestReal*`) were compiled but not run, and two of them (`TestRealS3DoorDedupCopyAndStatus`, `TestRealMinIOAndSFTP`) were split.
