# Changelog

All notable changes. The format is that of [Keep a Changelog](https://keepachangelog.com), the versions are [Semantic Versions](https://semver.org). The API of the module is the one of
`internal/api/openapi.yaml`; a change of it that breaks a caller is a change of the major version (of the minor one while the major is 0).

## [Unreleased]

### Changed
* `docs/verifying-releases.md` shows the checks against the release 0.20.0 (2026-12-30), the first made by the shared workflow `release-program.yml`: what passed (exit codes, `Verified OK`), what failed as it should (a changed file), and what was not run.
* `docs/verifying-releases.md` records that Scorecard counts the `.intoto.jsonl` assets of 0.20.0, and why `Signed-Releases` is 8 (the releases 0.19.1 to 0.19.3 have no provenance).
* `docs/verifying-releases.md` records the checks of 0.20.0 that were not run before: the attestation of the bill of materials, the attestation of the image (of the whole image, not of one platform), and that the program in the image and in the archive is the same file for `amd64` and `arm64`.
* `dependency-review.yml` calls the shared workflow `dependency-review.yml` of zystem/ci v0.1.7 (same severity, `high`) instead of its own copy. It no longer writes a summary comment in the pull request, and the required check is named `dependency-review / dependency-review`.

## [0.20.0] - 2026-12-30

The first release made by the shared workflow `release-program.yml` of zystem/ci: the files, the image and the chart are signed and attested by it, and the bill of materials is `blobgate-vX.Y.Z.spdx.json`.

### Added
* **`docs/allowed_signers`** holds the public signing keys of both maintainers (principal `*`), so that a tag can be checked with `git -c gpg.ssh.allowedSignersFile=docs/allowed_signers tag -v`; the second maintainer can make a release when the owner cannot. Not run: a tag signed with her key (none exists yet); `git tag -v` with her key. GitHub shows no signing key on her account yet, so her tags will not show "Verified" there until she adds it.
* **`docs/backup.md` says that the backups may lie on the nodes of a store**, and a test keeps it true (`TestBackupOnTheNodesOfAStoreSurvivesReconcileAndRepair`): a backup in `_backup/` of the directories of a store's nodes survives `:reconcile` (with `apply` and `min_age=0`) and the repair, and `verify` still passes. Asked by the owner on 2026-12-22 (the backup kept in the store, with no separate backup nodes). No program code changed. Not run: nodes other than `local`, the removal of a store with `force`, a restore from such nodes.

### Changed
* **The five calls of the shared workflows of zystem/ci move from v0.1.3 to v0.1.4** (commit `3a8d3bd`): `dco.yml`, `go-checks.yml`, `scorecard.yml`, `fuzz-pr.yml` and `release.yml`. v0.1.4 adds the optional input `sums-name` of `release-program.yml` (default `SHA256SUMS`, so nothing changes here) and the nim-analyzer image for Nim projects (not used here). Not run: a release with v0.1.4 (no tag was made); the checks of this pull request run the four other workflows.
* **The documents name CiNim, not Buildbot, as the runner of the weekly fuzzing** (`docs/fuzzing.md`, a comment in `fuzz-pr.yml`): Buildbot was removed from the cluster on 2026-12-27 (report of its session; the cluster was not looked at here). No behaviour changes.
* **`release.yml` passes the token and the user name of the chart login through `env:`** (`TOKEN`, `ACTOR`) and not into the text of the script (`${{ secrets.GITHUB_TOKEN }}` and `${{ github.actor }}` were written there); `printf` replaces `echo`, so a token is never read as an option of `echo`. Not run: a release with it (no tag was made); `actionlint` reports nothing.
* **The schedules of `fuzz.yml` are removed, the weekly and the monthly one**: the weekly run (10 800 s, with a corpus that is kept) is on CiNim, where it passed on 2026-12-26 (report of the CiNim session; its JUnit was not read here). The monthly run on GitHub (13 500 s) started from the corpus of the repository each time and threw away what it grew, so the weekly run on CiNim covers it; `fuzz.yml` stays for a run by hand (`workflow_dispatch`). Not run: a second weekly run on CiNim.
* **The five calls of the shared workflows of zystem/ci move from v0.1.2 to v0.1.3** (commit `65abc5d`): `dco.yml`, `go-checks.yml`, `scorecard.yml`, `fuzz-pr.yml` and `release.yml`. The new inputs of v0.1.3 are off or empty by default, so no setting here changes. Not run: a release with v0.1.3 (no tag was made); the checks of this pull request run the four other workflows.
* **`release.yml` calls `release-program.yml` of zystem/ci** (v0.1.2, by commit hash `39804df`): the job `build` makes the image, the chart and the archives, the shared job signs and attests them, checks them with `gh attestation verify` and publishes the release. From the next release: `SHA256SUMS` with `SHA256SUMS.sigstore.json` instead of `checksums.txt` and a `.sigstore.json` for each file; the signer is the shared workflow (`docs/verifying-releases.md`); the bill of materials is `blobgate-vX.Y.Z.spdx.json`; a release stops when `CHANGELOG.md` has no section for the version; a tag with a suffix is no longer marked a pre-release on GitHub. `tools/release/check.py attest` is removed (the shared workflow does that check). SLSA stays Build L2. Not run: a release with it (no tag was made); `actionlint` reports nothing.
* **Four workflows call the shared ones of `zystem/ci` (v0.1.2, by commit hash `39804df`)** instead of keeping their own copy (the rule of the maintainer of 2026-12-20): `dco.yml`, `scorecard.yml`, `fuzz-pr.yml` (`fuzz-pr-go.yml`, 300 s, with `--cache`) and the new `go-checks.yml`, which replaces `golangci-lint.yml` and `govulncheck.yml` (govulncheck v1.10.0 now, it was v1.9.0; golangci-lint v2.16.0 as before, with the `.golangci.yml` of the project; the daily schedule of govulncheck stays). The unit tests of `tools/fuzz.py` are a step of `ci.yml` now, since the shared fuzz workflow does not run them; the govulncheck step of `ci.yml` stays. **The check `dco` is named `dco / Signed-off-by` now**: the required checks of `main` must be changed with the merge. Dependabot moves the hash. Not run: the release (`release.yml` is unchanged and is moved in the next pull request), the shared workflows on `main` (the check of this pull request runs them).
* **`tools/fuzz.py` takes `--cache DIR`**, the fifth flag of the contract (the maintainer, 2026-12-20; the runner of Buildbot passes it). The Go build cache and the module cache go under it (`go-build`, `go-mod`) and nowhere else, the modules are fetched once before the fuzzing (`go mod download`, the only step that uses the network), and the fuzzing runs with `GOPROXY=off`. It is optional: the workflows of GitHub do not pass it and use the caches of `setup-go` as before. A `--cache` that is inside `--corpus` or contains it is refused (exit 2). Run on 2026-12-20: the tests (9, two new), a run of one target for 4 seconds with an empty `--cache` (54 s with the download, 0.7 GiB of cache; nothing but the corpus in `--corpus`) and again with the cache in place (6.7 s). Not run: Buildbot with the flag; a wiped cache in the middle of a run.
* **Dependabot watches the two images of `tools/sdk-check`** (`.github/dependabot.yml`, the folders `cpp` and `swift`, weekly, one group): it moves the digest of `ubuntu:24.04` and `swift:6.1`, and the major and minor versions are ignored, because the checks are tied to those two tags (Swift 6.0 crashed in SwiftPM, see `tools/sdk-check/README.md`). Not run: the first Dependabot run (it is after the merge), and whether Dependabot proposes a digest of the same tag when the tag is not newer (read from its log, not assumed).
* **One entry point for the fuzzing, `tools/fuzz.py`**, the same flags in every repository: `--seconds N --corpus DIR --crashes DIR --junit FILE` (the rule of the maintainer of 2026-12-20; [docs/fuzzing.md](docs/fuzzing.md)). It replaces `tools/fuzz/run.py`: it divides the seconds among the targets, keeps the corpus of each in `DIR/<package>.<Target>/` (seeded from the repository when empty, copied into and out of the fuzz cache of the go tool; **the go tool has no merge step**, so the corpus is not minimised), replays the saved crashes first, writes the crashes to `DIR/<package>.<Target>/` and leaves nothing in the working tree, and writes JUnit with `seconds_requested`, `seconds_measured`, `execs`, `corpus_files` for each target. It exits 0 only when no target failed and each measured at least 90 % of its seconds; it uses no network (`GOPROXY=off`, so the workflows run `go mod download` first). `fuzz-pr.yml` and `fuzz.yml` call it. **The monthly run of `fuzz.yml` had a timeout of 120 minutes for about 225 minutes of work and would have been cut: it is 300 minutes now** (the longest a job may run is 360). `fuzz.yml` starts from the corpus of the repository every time, so it is a stop-gap: the regular fuzzing with a corpus that is kept goes to Buildbot, and its schedules are removed after the first run there has passed. Run on 2026-12-20: the tests of the entry point (7, one of them a real run of 3 seconds), a run of two targets (6 seconds in all, no failure), and a run with a target made to crash (the input was saved to `--crashes`, the exit code was 1, a second run replayed the input first and failed, and nothing was left in the working tree). Not run: all 15 targets in one run (the check of this pull request does it), the two workflows, Buildbot.
* **The two base images of the `Dockerfile` are pinned by digest**: `golang:1.26.12-alpine@sha256:4d2cf55d…` (builds) and `gcr.io/distroless/static:nonroot@sha256:8ce6dd87…` (runs), the digests of the multi-architecture indexes, read on 2026-12-19. The settings `GO_VERSION` and `RUNTIME_TAG` are gone: no workflow passed them, and a tag in a variable cannot be read by Dependabot, which now updates both lines. This completes the pins for the Scorecard check `Pinned-Dependencies`. **The runtime image changes with the pin**: `distroless/static:nonroot` is rebuilt daily, so the next release has the base of 2026-12-19 and not the one the tag points to on the day of the build; it is the same until Dependabot moves it. Run on 2026-12-19: `docker buildx build --check` (no warnings), the build for linux/amd64 (it started and printed `blobgate pin-test` and the commit) and for linux/arm64 (built, not started). Not run: the comparison of the program in the image with the archive (`reproducible` in CI does it on the pull request).
* **The base images of `tools/sdk-check/cpp` and `tools/sdk-check/swift` are pinned by digest** (`ubuntu:24.04@sha256:b70dd3c4…`, `swift:6.1@sha256:2f011429…`, the digests of the multi-architecture indexes, read on 2026-12-19), for the Scorecard check `Pinned-Dependencies` (7 of 10 with four images unpinned; the two of the main `Dockerfile` are left). Run: `docker buildx build --check` of both (no warnings) and a pull of both images by digest. Not run: the two builds themselves (about 15 and 10 minutes) and the SDK checks on the new base; Dependabot was not set up for these two folders then, and is now (the next entry).
* `docs/verifying-releases.md` shows the output of the checks against the release 0.19.4 (2026-12-17), the first with the provenance step in the release job; what was not run is written there.

### Fixed
* **`tools/fuzz.py --cache` takes a relative path.** It was passed to the go tool as given and `go` stopped with `GOMODCACHE entry is relative; must be absolute path`; the script now makes it absolute. Found by the CiNim run of 2026-12-23. A test runs the script with relative `--cache`, `--corpus`, `--crashes` and `--junit` and reads the JUnit with an XML parser (it fails without the fix: 1 error).
* **`tools/fuzz.py` measured at most 59 seconds of any run**: it read only the form `elapsed: 59s` of the progress line of the go tool, and after the first minute the tool prints `1m3s` (and `1h2m3s`), so a target that ran for 240 s was counted as 59 s and failed the 90 % rule (found by the Buildbot session on 2026-12-21 from the first build of esror, which has the same pattern). The pattern reads hours, minutes and seconds, with a test of five forms. Run on 2026-12-21: the 10 tests, and one target for 75 s (`seconds_measured` 75, 1.77 million runs; before the change it would have said 59). Not run: Buildbot with the change.
* **Two compiled Python files were in the repository** (`tools/fuzz/__pycache__/*.pyc`, added by mistake with the fuzzing tools): the Scorecard check `Binary-Artifacts` found them (score 8 of 10). They are removed, and a new `.gitignore` keeps `__pycache__/`, `*.pyc` and the local `build/` out. Not run: Scorecard after the change (its next run is after the merge).
* `docs/verifying-releases.md` said that the workflow of Scorecard is not in the repository; it is (`.github/workflows/scorecard.yml`, on every push to `main`). The page now says what the run after the release 0.19.4 shows for `Signed-Releases` and what it does not show.
* **`FuzzParseCopySource` wrote the pair back without encoding the bucket**, so the input `%25/0` (the bucket `%`) failed the round trip on the first pull request that ran `fuzz-pr.yml` on a new head. The fault was in the target, not in `parseCopySource`: the whole path is URL-encoded by a client, the bucket too. The target now encodes both and `%25/0` is a seed. 60 s of the target after the change (490 thousand runs) found nothing.

## [0.19.4] - 2026-12-17

The program is the same in what it does: functions that were too long are split, and three new checks run in CI. **Nothing is to be done to upgrade** ([docs/upgrading.md](docs/upgrading.md)).

### Added
* **`golangci-lint` runs on every pull request and push to `main`** (`.github/workflows/golangci-lint.yml`, v2.16.0, built with the Go of `go.mod`), with an explicit list of linters in `.golangci.yml`: `govet`, `staticcheck`, `ineffassign`, `errcheck`, `gocyclo` (threshold 30), `misspell`, `unused`, `gosec` and `gofmt`. It replaces the Go Report Card, which was shut down. The first run showed 149 findings, with the output cut to 50 per linter (the tool's default; the cut was lifted in `.golangci.yml`, and `gosec` alone then showed 106 and `gocyclo` 97 at the threshold 15). All are mended: a dropped error is written `_ =` (`queue` of the repair queue logs and counts what it cannot write, so the two background calls that ignore its result say so), 84 `//nolint:gosec` in test files carry the reason next to them, the modes of scratch files and directories in tests are tighter where the test allows (33 changed), `ineffassign` and the `staticcheck` rewrites are done, and 19 functions above the threshold were split (7 in the program: `main`, `admin`, `(*Mirror).put`, `putObject`, `Config.Check`, `VerifySigV4`, `complete`; 12 tests) with no change of behaviour: `go test ./...`, the process test of a killed leader and 60 s of `FuzzStoreBody` pass. No linter was dropped; the threshold of `gocyclo` is 30, the default of the tool, and at 15 the count is 97 functions (a later change may lower it). Not run: the workflow itself (the first run is this pull request). See [docs/linting.md](docs/linting.md).
* **`FuzzStoreBody` reached the node checks only now**: its seeds named the kind `nodes`, which `Config.Check` refuses at once; they name `mirror` as the program does.
* **`govulncheck` has its own workflow, `.github/workflows/govulncheck.yml`**: on every pull request and push to `main`, and once a day (04:43 UTC), so that a vulnerability that is published later is found without a change of the code. A finding fails the run. The same command stays a step of `ci.yml`, which a release waits for. Before this the check ran only as the last step of the `test` job, after the tests, and never on a schedule. Not run: the schedule (the first scheduled run is after the merge).

* **Seven new fuzz targets for the parsers of what a client sends** (`internal/api/fuzz_test.go`): the `Range` header, `x-amz-copy-source`, the metadata headers, the XML bodies of complete and delete (now `parseCompleteBody` and `parseDeleteBody`, the same code as before moved into functions so that the target calls what the server calls), the JSON of the admin call that registers a store, and the connection string of a node. Each checks what the answer must satisfy, not only that nothing panics ([docs/fuzzing.md](docs/fuzzing.md)). `FuzzOpen` of `seal` and `store` now check what opens (only for its own place, and sealed again opens the same), and two round-trip targets are new (a changed byte is refused). Run on 2026-12-16: 45 seconds each (30 for the sealing ones) with no finding. **`fuzz-pr.yml` fuzzes every target for 20 seconds on every pull request and push to `main`**; `fuzz.yml` (weekly, monthly) now runs every target, not four; both run `tools/fuzz/run.py`, which writes `results.xml` (JUnit) and keeps the crashing inputs as a build artifact. Not run: the workflows (first runs after the merge), hours of fuzzing.

### Changed
* **The release job checks its own provenance and publishes the bundles.** After the attestations it runs `python3 -I tools/release/check.py attest`: the attestation bundle must name every archive and the chart (by SHA-256), is put next to each as `<file>.intoto.jsonl` (a release asset, for the Scorecard check `Signed-Releases` and for a check without a call to GitHub), and `gh attestation verify` must pass for each of them (from the bundle and from GitHub) and for the image and the chart in the registry, with `release.yml` of this repository and the tag as the policy; a failure fails the release. The level is **SLSA Build L2**; L3 is not claimed ([docs/verifying-releases.md](docs/verifying-releases.md)). Run on 2026-12-16 on the files of the release 0.19.3 (passes, and fails for a changed file and for the tag of another release). Not run: the step in the release job itself (the next release is the first with it), and whether Scorecard counts the assets.

### Changed
* Nothing in the program. The dependencies of 0.19.3 were tried against real servers on 2026-12-15, on a cluster of three rqlite nodes (10.5.1, `tools/rqcluster`): the FTP library `jlaffaye/ftp` `v0.2.5-0.20261123020948-2ec04ba41be0` and the AWS SDK `service/s3` 1.118.1 pass `TestRealWebDAVAndFTPMirror`, `TestRealNodeAwayAndLostDisk` and `TestRealThreeKindsAndNames` (SFTPGo, `drakkan/sftpgo:latest` with the digest `sha256:0696fa76dce518256ab2defbe64be3a2cc8ec3c64e419069ba35a877cc3f236a`, over FTP) and `TestRealSeaweedS3` (SeaweedFS 3.85); the same tests pass on 0.19.2 (`jlaffaye/ftp` v0.2.4, `service/s3` 1.116.0). Not run: Ceph, an FTP server other than SFTPGo, FTP with TLS, a connection cut in the middle of a transfer.

## [0.19.3] - 2026-12-14

Dependencies are updated. **Nothing is to be done to upgrade** ([docs/upgrading.md](docs/upgrading.md)).

### Changed
* Go modules: `github.com/aws/aws-sdk-go-v2` 1.48.0 → 1.49.1, `service/s3` 1.116.0 → 1.118.1, `credentials` 1.21.3 → 1.21.11, `smithy-go` 1.28.9 → 1.29.0, `github.com/rclone/rclone` 1.76.0 → 1.76.1, `golang.org/x/net` 0.64.0 → 0.65.0, and the indirect ones (`x/crypto` 0.61.0, `x/sys` 0.51.0, `x/term` 0.49.0, `x/text` 0.45.0, `pkg/sftp` 1.13.13, the other `aws-sdk-go-v2` modules, `otel` 1.47.0). **`github.com/jlaffaye/ftp` (an indirect dependency, through rclone) is a pre-release version, `v0.2.5-0.20261123020948-2ec04ba41be0`**, because rclone 1.76.1 asks for it. **The FTP backend of rclone is built into blobgate** (`internal/store/backends.go`), so the stores of type `ftp` use it; it was not tried against an FTP server for this release (see below). `service/s3` 1.119.0 is not taken: the Go checksum database did not know it on 2026-12-14.
* GitHub Actions: `sigstore/cosign-installer` 4.1.3 → 4.1.4, `github/codeql-action/upload-sarif` 4.39.4 → 4.39.6 (pinned by commit, as before). Not part of the program.
* Run on 2026-12-14: the tests, the analysis and the build of both pull requests in CI (all checks passed), and CI on `main` after the merge. Not run: a store of type `ftp` against a real FTP server with the new library, the stores against real S3 servers with the new SDK beyond what the tests do, Ceph, Kubernetes.

## [0.19.2] - 2026-12-14

The client of hsmgate offers ALPN, which hsmgate 0.13.0 requires. **Nothing is to be done to upgrade, but update blobgate before hsmgate 0.13.0** ([docs/upgrading.md](docs/upgrading.md)).

### Changed
* The client of hsmgate is `github.com/zystem/hsmgate/client` v0.1.1 (it was v0.1.0). The only change is that its TLS handshake offers the ALPN protocol `http/1.1`. **A service of hsmgate that requires ALPN** (hsmgate 0.13.0, released on 2026-12-14) **refuses v0.1.0 with `tls: internal error`**, so with such a service blobgate 0.19.1 and older cannot reach it, in every mode that uses hsmgate (`hsmgate-key`, `hsmgate-rows`, the key of the backups). A service without the requirement accepts v0.1.1 too, so the update is safe in both orders: **update blobgate before the hsmgate service is updated**. Test `TestHsmgateClientOffersALPN`: a stand-in that refuses a handshake with no ALPN protocol; it fails with v0.1.0 and passes with v0.1.1. Run on 2026-12-14 against the real hsmgate 0.12.2 (software token), with and without `require_post_quantum`; not run: hsmgate 0.13.0 itself, a card.

## [0.19.1] - 2026-12-14

The program in the image and the one in the archive are the same file, and `blobgate version` prints the commit. **Nothing is to be done to upgrade** ([docs/upgrading.md](docs/upgrading.md)).

### Changed
* **The program in the image and the one in the archive are the same file.** Both builds use `-trimpath -buildvcs=false` and write the commit with `-X main.commit`; `blobgate version` prints a second line, `commit <sha>` (the first line is as before). Until now the archives carried the stamp of the go tool with `vcs.modified=true` (the release job had written `meta.json` and `dist/` into the folder), and the image carried none, so their SHA-256 differed. `tools/release/check.py same` builds both for `amd64` and `arm64` and compares them, and `tools/release/check.py clean` refuses a tree that is not clean; CI runs both, the release job runs `clean`. Run on 2026-12-14 on this machine: `same` for `amd64` and `arm64`, identical; `clean` on a clean clone and on one with an extra file. Not run: a release made with it.

## [0.19.0] - 2026-12-12

The settings of the backups change (**breaking, for the backups only**: read [docs/upgrading.md](docs/upgrading.md) before you update if backups are set); nothing else needs a step.

### Changed
* The client of hsmgate is the module `github.com/zystem/hsmgate/client` v0.1.0 (it was `internal/hsmgate`, moved there); no change of behaviour. As a side effect of the module, the client certificate and the CA file of hsmgate are read again when they change, so a renewal by cert-manager is seen without a restart. Run against the real hsmgate 0.12.2 (software token), with and without `require_post_quantum`; not run: a renewal of the certificate under a running blobgate.

### Added
* **The key of the backups can be kept in hsmgate**: `blobgate backup-key wrap` seals `BLOBGATE_BACKUP_KEY` with the key of hsmgate that the program already uses, with the context `blobgate/backup-key/v1|` (`BLOBGATE_HSMGATE_BACKUP_CONTEXT`), and prints the ciphertext (`BLOBGATE_BACKUP_KEY_SEALED`, instead of `BLOBGATE_BACKUP_KEY`). The policy of hsmgate needs that prefix in `aad.allow`. A restore then needs hsmgate to answer ([docs/backup.md](docs/backup.md)). `backup-nodes export` prints the ciphertext as `keySealed`. Run against a stand-in and the real hsmgate 0.12.2 (software token); not against a card.
* **`blobgate backup-nodes seal`** seals the list of the backup nodes (with the passwords of the nodes) under `BLOBGATE_BACKUP_KEY`; the text is `BLOBGATE_BACKUP_NODES_SEALED`.
* **`blobgate backup-nodes export`** prints the settings of the backups (`BLOBGATE_BACKUP_NODES_SEALED`, `BLOBGATE_BACKUP_KEY`) as two Kubernetes Secrets, to keep outside the cluster; it opens the backup nodes first and prints nothing unless a backup is there ([docs/backup.md](docs/backup.md)).
* Chart: `backup.keySecret` names a second Secret that holds the backup key (the default is `backup.existingSecret`, as before).

### Changed (breaking, for the backups only)
* **`BLOBGATE_BACKUP_NODES` is not read any more**: the list of the backup nodes holds passwords, and it is only given sealed (`BLOBGATE_BACKUP_NODES_SEALED`, made by `blobgate backup-nodes seal`). With the old variable set the program, and the commands `backup`, `verify`, `restore`, stop and say what to do. The chart reads the key `nodes` of `backup.existingSecret` into the new variable, so that Secret must hold the sealed text.

### Removed
* `BLOBGATE_BACKUP_PLAINTEXT`: backups are always sealed. A backup that an older version wrote plain is refused with words.

## [0.18.0] - 2026-12-12

The secrets of the stores can be sealed by hsmgate instead of under a key in the environment. **Nothing is to be done to upgrade**: the default mode is the one of 0.17.1 ([docs/upgrading.md](docs/upgrading.md), [docs/hsmgate.md](docs/hsmgate.md)).

### Added
* **Mode `hsmgate-rows`: hsmgate seals each secret of a store itself** (`BLOBGATE_SEAL_MODE=hsmgate-rows`), so that no key of the secrets is in the program. The rows of `storage_stores.secret` become `vault:v1:…` with the context `blobgate/store/v1|<store>` (`BLOBGATE_HSMGATE_STORE_CONTEXT`); `blobgate stores reseal -to hsmgate-rows|local [-dry-run]` moves them in either direction (each new value is opened again before it is written, a row changed meanwhile is not overwritten); with `BLOBGATE_SEAL_KEY` still set the program reads both formats. At start the program seals and opens a test value with hsmgate. While hsmgate does not answer, an open store is served, and a store that has to be opened, registered or changed is answered `503 seal_unavailable` (new code of the API), without asking hsmgate again for 3 seconds. A value larger than hsmgate takes (`max_bytes`, 8 KiB) is refused when the store is saved, with words. Run against the real hsmgate 0.12.2 with its software token only; the page is [docs/hsmgate.md](docs/hsmgate.md).
* **The key of the stores' secrets can be kept in hsmgate** (`BLOBGATE_SEAL_MODE=hsmgate-key`). `blobgate seal-key wrap` seals `BLOBGATE_SEAL_KEY` with a key of [hsmgate](https://github.com/zystem/hsmgate) and prints the ciphertext (`BLOBGATE_SEAL_KEY_SEALED`); the program opens it once at start, with a client certificate over TLS 1.3 (the hybrid key exchange with ML-KEM that Go offers by default, which hsmgate's `tls.require_post_quantum` accepts), and then goes on exactly as with `BLOBGATE_SEAL_KEY`. The rows of the database do not change, so there is no migration, and going back is possible. The default is still `local`, the key in the environment. New settings `BLOBGATE_SEAL_MODE`, `BLOBGATE_SEAL_KEY_SEALED`, `BLOBGATE_HSMGATE_URL`, `_KEY`, `_CA`, `_CERT`, `_KEYFILE`, `_CONTEXT`; the page is [docs/hsmgate.md](docs/hsmgate.md). Run against the real hsmgate 0.12.2 with its software token only: not against a card.

## [0.17.1] - 2026-12-11

### Security
* **Built with Go 1.26.12 and `golang.org/x/net` 0.64.0.** `govulncheck` found five vulnerabilities in Go 1.26.11 and `x/net` 0.62.0 that the program calls (GO-2026-7037, GO-2026-7039, GO-2026-7049, GO-2026-7051, GO-2026-7052: `net/http`, `mime/multipart` and HTTP/2 code). `golang.org/x/crypto` is 0.60.0 with it. Update from 0.17.0 and older.

### Fixed
* **The start of the program, and of a test, could fail with `duplicate column name` on a cluster of rqlite.** The migration adds a missing column with `ALTER TABLE ... ADD COLUMN`; rqlite's node that sends a call on to the leader tries it at least twice by itself, and when the first try was applied and lost its answer the second was refused. The migration now looks again, and goes on when the column is there. Test: `TestMigrateWhenAnAlterIsAppliedTwice` (fails before the change with the same error).

### Changed
* The tests of the API remove the folders of their nodes only after their servers are closed (a write still running at the end of a test wrote into a folder that was being removed: `directory not empty`). No change of the program.
* The test of the migration (`TestMigrateWhenAnAlterIsAppliedTwice`) runs on a cluster of two rqlite nodes of its own: on the shared one it dropped the tables that the tests of `internal/api` were using at the same time (`no such table`).
* The three published security advisories are linked from this changelog and from `SECURITY.md`.

## [0.17.0] - 2026-12-09

### Changed
* **The tests run on a cluster of rqlite, never on a single node** (a single node has no forwarding to a leader and no election): CI and `go run ./tools/rqcluster` start three nodes and one address in front of them that sends each connection to a ready node in turn, the tests of the program as a process and of the backups start two nodes of their own (`internal/rqtest`), and the tests of the API refuse an address that names a single node.

### Fixed
* **A write could remove the blocks of the object it had just fixed.** rqlite's node that sends a call on to the leader tries it at least twice by itself; when the first try was applied and lost its answer, the second was refused (the upload row was gone) and a write in one call took that as "not fixed", answered `404 no_such_upload` and removed the blocks: the object, or the version it replaced, could no longer be read. The blocks are now removed only when the database says the object is not the one written, and such a write is answered `503`. Test: `TestACommitAppliedTwiceKeepsTheObject` (fails before the change). Advisory: [GHSA-49rw-m335-6rhj](https://github.com/zystem/blobgate/security/advisories/GHSA-49rw-m335-6rhj).
* **A call to the database is given up after 8 s instead of 15 s**, and rqlite is told to give up sending a call on to the leader after 6 s (its own default is 30 s). When the leader of a cluster of rqlite was killed, the calls that were open waited 15 s and were refused.
* **Calls that the database did not run are sent again for up to 3 s**: a read on any failure of the database, a write only when no connection could be made or rqlite answered that it has no leader (any other answer may follow a try that rqlite's node made by itself and that the leader ran). New metric `blobgate_database_retries_total`. Tests: `TestWhatIsSentAgain`, `TestRqliteLeaderIsKilled` (three rqlite nodes in Docker, two replicas, the leader killed under writes and started again 22 to 24 s later: in eight runs every write sent after the kill succeeded, the first 1.4 to 2.9 s after it; 0 to 8 writes of about 3,000 a run, open at the kill or answered with an error after a try of rqlite's own, were refused; no acknowledged write was lost).

## [0.16.0] - 2026-12-08

### Changed
* **A bucket with versioning on is refused.** Registration and `:check` of a store of kind `s3` (and of a mirror with S3 nodes) now ask the bucket whether versioning is on, before they write anything: a bucket that keeps every removed object as an old version never gives its room back, and both used to answer `ok` (seen on Ceph RGW, 2026-12-04). `Enabled` is refused with `storage_unreachable`; `Suspended` and a server that does not answer the question are accepted with `warnings` in the answer. A store that is already registered on such a bucket keeps working and is refused by its next `:check`. Tests: `TestCheckVersioning`, `TestRealVersionedBucketIsRefused`.

### Fixed
* **The first write after a node went silent no longer waits for the node's timeout** (33 s with the default of 30, measured on a real network on 2026-11-29). In a store whose `min_acks` is less than its nodes, a write is answered once `min_acks` nodes have the whole block and the others have had as long again as the write took (at least 2 s): a node still writing is left behind, its copy is queued, and until its own write ends the next writes, deletes and reads leave it out. The probe of the status page (`BLOBGATE_PROBE_SECONDS`) now leaves out a node that missed 2 probes in a row as well, so a node that went away is often found before a call meets it. A store that needs every node (`min_acks` 0) waits for every node as before. New metric `blobgate_nodes_left_behind_total`. Tests: `TestSilentNodeIsLeftBehind`, `TestProbeLeavesOutASilentNode`, `TestSlowNodeIsLeftBehindAndEndsWell`, `TestEveryNodeIsWaitedForWhenAllAreNeeded`.
* **A write no longer waits for a node's answer about its room.** Every write asked the nodes how much room they have (one after the other, up to 3 s each) when the last answer was older than 5 s, so a silent node added 3 s to the first write after it went away. The last answer is now used and the nodes are asked again in the background, all at once; only the first write after a start waits. Test: `TestFreeDoesNotWaitForANodeThatHangs`.
* The settings of the node timeouts were read and written without a lock by goroutines of earlier calls (a data race, found by a test under `-race`).

## [0.15.0] - 2026-11-29

### Added
* **A limit on failed calls**, on by default: `BLOBGATE_AUTH_FAILURES_PER_MINUTE` (60; `0`: no limit; chart `config.authFailuresPerMinute`). An address that presented a wrong token, grant, access key or signature that many times in a minute is refused until the minute is over, with the right credential too (`429 too_many_failures`, S3 door `503 SlowDown`, `Retry-After`). Callers behind one ingress, proxy or NAT share the limit and headers are not read: there set `0` and limit at the ingress. `blobgate_refused_total` counts `auth_limit`.

### Fixed
* **A node that does not answer is no longer waited for again and again.** Every 10 seconds the next writes (all that came at once) tried such a node again and waited for its whole timeout and retries; a delete, an overwrite and the question about free space asked it each time. The node is now asked again in the background, and calls go on without it until it has answered; its copies and removals are queued as before. The calls that meet the failure first still wait for it, and so does a write that cannot have `min_acks` without the node. Test: `TestSilentNodeIsWaitedForOnce`.

## [0.14.0] - 2026-11-28

### Security
* **Sending a part again can no longer damage what was acknowledged.** Every attempt of a part wrote the same file on a node: a retry that failed removed the block of the part that had been accepted (the completion then answered `200` and the object could not be read), and in a sealed store a retry that came late replaced the block with other bytes. Every attempt now has a file of its own, which is never written twice; a failed attempt removes only its own, and the files of the attempts that an object does not use are removed after its completion. **All releases up to 0.13.1 have this.** Advisory: [GHSA-3hjv-6mcw-9xqr](https://github.com/zystem/blobgate/security/advisories/GHSA-3hjv-6mcw-9xqr).

### Changed
* **Not compatible with earlier releases** (the layout of a store is now 2): the name of a block of a part carries the attempt. Stop every replica of an older version before this one writes; an older program cannot read objects written in parts by this one. Objects written by earlier releases are read as before.

## [0.13.1] - 2026-11-28

### Security
* **An abort no longer removes the blocks of a completed upload.** `DELETE ?upload=<id>` (S3: AbortMultipartUpload) removed the directory of the upload without asking whether it was still one: after a completion those blocks are the object's, so the object was lost on every node (with `dedup`, every object that shares them). An abort at the same moment as the completion could acknowledge the completion and remove its blocks. An abort now claims the upload first, in one transaction, and removes blocks only when it got it. **All releases up to 0.13.0 have this.** Advisory: [GHSA-jvmx-jrvc-p6mf](https://github.com/zystem/blobgate/security/advisories/GHSA-jvmx-jrvc-p6mf).
* A sweep that died between claiming an expired upload and writing down the removal left blocks that nothing remembered; the removal is now written down in the transaction of the claim.

## [0.13.0] - 2026-11-27

### Security
* **An error no longer tells a caller about the inside.** The detail of a failure of the database or of a node carried its text: hosts, paths, node ids, the address of rqlite; `/readyz`, which asks for no token, did too. A caller now gets what kind of failure it was and `(ref <id>)`; the log line with that `ref` has the whole text, with the passwords and tokens of URLs taken out. A `507 store_full` no longer names the nodes.
* **S3: one answer for a wrong signature and for an access key that is no tenant** (`403 SignatureDoesNotMatch`, and the same work is done for both). `InvalidAccessKeyId` is not answered any more.

### Added
* `BLOBGATE_HELD_BLOCKS_PER_TENANT` (chart `config.heldBlocksPerTenant`). With more than one tenant, one of them now takes at most three quarters of the places by default.
* Metrics `blobgate_held_blocks`, `blobgate_held_wait_seconds`, `blobgate_staged_bytes`; `blobgate_refused_total` counts `busy`.
* The report of a reconcile has `strays_total`.

### Changed
* **Quotas are hard limits.** They are decided by the transaction that records the object or the part, so writers at once cannot pass them together; the parts of uploads that have not ended count (a part over the limit is `507` when it is sent, and no longer only the completion), and so does an object that comes back from the trash. The table `storage_guard` gains a column `quota`.
* A cell of the database that is not what its column is (a text where a number belongs) is now an error (`503`), not a silent zero.
* A reconcile asks the database about 500 directories at a time and no longer keeps the listing of the nodes and the whole inventory in memory; its report lists at most 1000 strays; `apply` still queues all that are old enough. New indexes by generation are made at start.
* Integers from rqlite are no longer read through a floating-point number, which loses the last digits above 2^53.
* The documents say that the secrets must be random text: there is no password stretching.

## [0.12.0] - 2026-11-26

From this release on only the latest release is supported ([SECURITY.md](SECURITY.md)): the earlier releases, 0.11 and 0.10 among them, are no longer supported and the fixes below are not backported.

### Security
* **An expired upload and its completion can no longer both win.** The sweep removed the blocks of an upload before it deleted the row, while a completion could publish the same generation: an object could be left whose blocks were deleted from every node. The sweep now claims the upload (deletes the row, in a transaction, only if still old enough), and a commit requires the row in its own transaction; of the two exactly one wins and a completion that lost is `404 no_such_upload`. A removal queued by the reconcile asks again who owns the directory when it is done. A commit that answered with a database error no longer removes the blocks unless the database says the generation is not the object's.
* **S3: what the signature does not cover is not believed.** A header that decides what a call does (the source of a copy, the metadata directive, metadata, checksums, `Content-MD5`) that is not in `SignedHeaders` is `403 AccessDenied`; the XML bodies of DeleteObjects and CompleteMultipartUpload are checked against the signed digest (before, a body could be changed in flight and the delete was done); declared checksums (`x-amz-checksum-*`, in a header or a trailer) are checked, and one of an unknown algorithm is refused; the trailer of a signed stream is checked. A chunk of a streamed body is no longer held whole (up to 16 MiB) before it is checked.
* **`If-Match` and `If-None-Match` are decided by the transaction that writes.** Two writers under the same condition could both pass and the second overwrote the first; now one is `412`. A weak tag (`W/"..."`) no longer matches `If-Match`. A completion of an upload honours them too.
* **Encryption keys are checked.** A key id is written one way (`1`, not `01`); an update that would drop a key that blocks are sealed with, or change the text of a key under its id, is refused; two spellings of one id with different texts no longer leave the choice of the key to the order of a map.
* **Repair tasks are settled by revision, and a copy that cannot be written down refuses the write.** A task replaced in the same second could be closed by the old one; an error of the queue was ignored while the write was acknowledged with fewer copies. New metric `blobgate_repair_enqueue_errors_total`.

### Changed
* **Slow readers no longer keep writers out of the places of `BLOBGATE_HELD_BLOCKS`.** Measured in a cluster with 0.11.6 (docs/benchmark.md): 40 slow readers that came first took all 32 places, and every writer and every part after them was told `503 busy` for as long as the readers lasted. A kind of call (reads; writes of many blocks and parts through the S3 door) now takes at most three quarters of the places (24 of 32); the last quarter is left for the other kind, and the total is still the limit of memory (32 blocks, 256 MiB). The price: with no writers about, slow readers alone can hold 24 blocks and not 32, so the 25th reader is told `503 busy` a little sooner; raise `BLOBGATE_HELD_BLOCKS` if that matters (and the memory limit with it). Test: `TestSlowReadersDoNotTakeThePlacesOfWriters`.

## [0.11.6] - 2026-11-21

### Fixed
* **The status page finds a local node whose directory cannot be read.** The local backend of rclone logs such a directory and lists it as empty, so the probe called the node `ok` (shown with mode 000). The probe now reads the directory of a local node itself; it is `dead` after three probes. Network backends were found before.
* **A part of a multipart upload through the S3 door is held under the places of `BLOBGATE_HELD_BLOCKS` too.** The part is read whole into memory, and 24 clients that sent 6 MiB of a part of 8 and stopped held 200 MiB with no bound (the same test with the places: 33 MiB with 4 places, the others told `503 SlowDown` with `Retry-After`). Found while measuring the limit of 0.11.5 in a cluster, which covered reads and writes of one object but not the parts.
* **A part whose client leaves, or is ended for being quiet, is answered `400 IncompleteBody`.** The handler answered with status 0 and `net/http` stopped it with a panic (`invalid WriteHeader code 0`, the connection was closed and a line was logged).

## [0.11.5] - 2026-11-20

### Added
* `BLOBGATE_HELD_BLOCKS` (default 32) and `BLOBGATE_CLIENT_IDLE_SECONDS` (default 120), in the chart `config.heldBlocks` and `config.clientIdleSeconds`; the new answer `503 busy` with `Retry-After`.

### Fixed
* **Clients that go slow or quiet no longer hold memory and places without end.** Measured with 48 clients that took one byte of a big object and stopped: the module held 385 MiB (a block of 8 MiB each), and the same for 48 writers of no known length that sent 3 MiB and stopped; the limit `BLOBGATE_THREADS` that the documents named for it bounded only the reads from the nodes (the place was freed before the block was sent). With the default memory limit of the chart (512 MiB) some 60 slow readers would have ended the process. Now the blocks held for clients are bounded by `BLOBGATE_HELD_BLOCKS` (the same test: 32 MiB with 4 places), a call that finds no place is told `503 busy`, and a client with no byte moving for `BLOBGATE_CLIENT_IDLE_SECONDS` is ended, which also frees the places of `BLOBGATE_THREADS` that quiet writers into a store that seals held for ever (four quiet writers stopped every such write).
* Tests of a client that leaves in the middle of an object (no slot or goroutine is left), one that stalls (it does not stop the others even with one read at a time), and a node that gives out after the first blocks went (the reader meets a cut, never a short answer that looks whole).

## [0.11.4] - 2026-11-20

### Fixed
* **A read that meets a damaged copy repairs it.** A node that gives back a block with the wrong bytes or the wrong length was already passed over (the client never gets wrong bytes: tested with a flipped byte, zeros, a block cut short or in half, longer, and empty, in a plain and a sealed store, on either node, and with both nodes damaged the read is refused with 5xx), but the damaged copy stayed until the deep check (`BLOBGATE_DEEP_CHECK`, off by default) found it, and with the other copy the only good one a second damage would have lost the block. The read now queues a repair for the node it found damaged (the metric `blobgate_node_errors_total` has `op="damaged"`). A damaged copy on a node that the reads do not reach (the first node answers) is still found by the deep check only.
* **A read that meets a node with no copy of a block repairs that too.** A node that lost a disk, or a directory, was put right only by the check of the inventory; a read that is answered by another node now queues the copy for it as well. Copies (`CopyObject` of the bytes, `UploadPartCopy`) and objects with `dedup` take the same path and were tested with a damaged node: they never carry its bytes.

## [0.11.3] - 2026-11-20

### Fixed
* **A node that stops in the middle of a block no longer takes the healthy nodes with it.** The bytes of a write went to the nodes one after the other, so a node whose connection was open and silent held up the next node's bytes until its own timeout, and the healthy node was cut by its own idle timeout at the same moment: `0 of 2 nodes took the block` with one node well (shown with a link that stops, `TestRealSlowAndStalledLink`). Every node now has a short queue (2 MiB) of its own; a node that takes nothing for half of `BLOBGATE_NODE_TIMEOUT_SECONDS` is left behind and the write goes on with the others (the copy for it is queued).
* **A dead node is met once, not for every block.** Every block of every write, and every read that began with it, paid the whole timeout of the dead node again (a write of 40 MiB took 87 seconds in the test, one of 100 MiB would take many minutes with the defaults). A node that fails a write or a read is now left for 10 seconds (the others are tried first; a write does not wait for it, and the copy is queued); the test above takes 23 seconds. During those 10 seconds a write that needs every node (`min_acks` equal to the number of nodes) is refused. Slow links: the idle timeout is measured from the moment the block is in the buffers of the connection, so a link slower than about 150 KB/s needs a larger `BLOBGATE_NODE_TIMEOUT_SECONDS` (docs/configuration.md); a link that is slow but moving is not cut (tested at 2 MiB/s with a timeout of 5 seconds).

## [0.11.2] - 2026-11-20

### Fixed
* **A store whose node is down or silent when it is loaded still serves.** The SFTP backend of rclone connects when it is made, so a replica that loaded a store (at start, or after a change of its settings) while one SFTP node was away or silent could not open the store at all: every call answered `502`, though `min_acks` and the other nodes were enough. Now such a node is put in as one that fails every call (the others serve and the copies for it are queued), and the nodes are opened again every 10 seconds, in the background, until it is back. A store that cannot reach `min_acks` nodes at load is still refused. Found with a frozen SFTPGo (`docker pause`: nothing answered, nothing closed), which also showed that WebDAV and FTP nodes in that state are given up by the idle timeout of 0.11.1 (`TestRealSilentNodes`).

## [0.11.1] - 2026-11-19

### Fixed
* **A node that dies with its connections open no longer holds a write for minutes.** A server that vanishes with no reset (a power cut, a cable pulled; shown with an S3 server stopped under open connections) answers nothing, and rclone waits five minutes for a byte and tries ten times: a part of an upload, or a write in one call, did not end for many minutes (a test of 9 minutes had not seen the refusal yet). The calls to nodes now give up after `BLOBGATE_NODE_TIMEOUT_SECONDS` (default 30) with no byte moving and are tried `BLOBGATE_NODE_RETRIES` times (default 3), so the write is refused with `503`, or, in a mirror with `min_acks` met by the other nodes, goes on and the copy for the dead node is queued. Found with SeaweedFS stopped in the middle of uploads in parts (`s3node_test.go`).

## [0.11.0] - 2026-11-19

### Changed
* **The ETag of an object made of parts is the one S3 makes**: the MD5 of the MD5s of its parts and `-<number of parts>`. The module now keeps the MD5 of every part (a column `md5` of the table of parts, added at start) and makes the ETag when the upload is completed. A tool that compares the ETag of a multipart object with its own calculation (the AWS CLI, `rclone`, a backup tool) now finds them equal. Objects that are written already keep the older name, and an upload that was going on at the upgrade is completed with it (its parts have no MD5); the ETag of an object does not change after it is written. See docs/s3-reference.md.
* The status page: on a narrow screen (a phone) a node of the details is a small card of labels and values, so that nothing has to be scrolled sideways; the two columns of the public view line up between the stores; the details table is wider on a big screen (checked in the light and the dark theme).

## [0.10.0] - 2026-11-18

### Added
* **ListMultipartUploads** in the S3 door (`aws s3api list-multipart-uploads`, `rclone backend cleanup`, the cleaning of tools that find uploads nobody finished): the uploads in parts of the tenant, by key and upload id, with `prefix`, `delimiter`, markers and `max-uploads`. The table of uploads gains a column (`one_call`, added at start) that tells a write in one call, which is not listed, from an upload in parts (during a rolling upgrade, a write in one call that an older replica makes may show in the list for the seconds it lasts).

### Fixed
* S3 door: **the names of the metadata go out in lower case** (`x-amz-meta-owner`), as S3 sends them: boto3 gave back `Owner` for what was written as `owner`. **A listing of nothing has `KeyCount` 0** (v2): the Java SDK read the missing one as null and failed. Found with the SDKs of Python, JavaScript and Java (`tools/sdk-check/`, docs/s3.md).

### Changed
* Tests only: the S3 door, deduplication, copies by reference and by ranges, and the status page are tested with real servers (SFTPGo's WebDAV, FTP and SFTP, Garage, SeaweedFS, and MinIO where its image is there), in CI with `BLOBGATE_DOCKER_TESTS=1`. No fault was found in the program.

## [0.9.0] - 2026-11-18

### Added
* **UploadPartCopy** in the S3 door (a part of an upload that is a range of an object): `aws s3 cp` and `mv` between keys now work for objects above the CLI's multipart threshold with no setting. The conditions on the source of a copy (`x-amz-copy-source-if-match`, `-if-none-match`, `-if-modified-since`, `-if-unmodified-since`) are checked in CopyObject and UploadPartCopy (they were `501`).

## [0.8.0] - 2026-11-18

### Added
* **A status page** (`/status`, `/status.json` open; `/v1/admin/status` with the admin token) on the main port: every node of every store is `ok`, `lagging`, `dead`, `full`, `slow` or `unknown`, and every store green, yellow or red. The open view has no store name, id, error or figure; a node is named by its optional `label` (`"label"` of a node when a store is registered) or `backend-position`. Every node is probed every `BLOBGATE_PROBE_SECONDS` (10). See docs/status-page.md.

## [0.7.0] - 2026-11-17

### Added
* **CopyObject in the S3 door** (`aws s3 cp s3://a s3://b`, `mv`, `rclone` server-side copy): in one store of sets (`dedup` on) the copy takes a reference on the set, in one transaction, with no byte read or written; any other copy reads the source and writes the destination through a pipe. `x-amz-metadata-directive` `COPY` or `REPLACE`. See docs/s3-reference.md.

### Changed
* The S3 door has always been served over TLS when `BLOBGATE_TLS_CERT_FILE` is set (it is one of the ports); this is now tested (a signed SDK call over https, plain http refused) and written in docs/configuration.md. Nothing in the program changed.

## [0.6.1] - 2026-11-16

### Changed
* **`BLOBGATE_THREADS` is 4 by default** (was 8): at most four blocks are held in memory at once by reads and sealed writes (up to 32 MiB instead of 64 MiB); more reads at one time wait for a place. Set `BLOBGATE_THREADS=8` for the old value.
* `golang.org/x/crypto` v0.59.0 (fixes GO-2026-5932, which the program did not call); the VEX document (`vex/blobgate.openvex.json`) is now empty. A `main` that is protected for everyone and a VEX document are new in the repository.

## [0.6.0] - 2026-11-14

### Added
* **The S3 door** (`BLOBGATE_S3_PORT`, off by default): the AWS CLI, `s3cmd`, the SDKs and presigned addresses read, write, list, delete and upload in parts to a tenant's objects (Signature Version 4, signed and streamed payloads); the access key is the
  tenant, the secret key is `blobgate s3-key <tenant> <secret>`, the bucket is a store. Parts are at most 8 MiB and all but the last of one size. Not answered: CopyObject, ListMultipartUploads, versions, ACLs, policies
  (`501 NotImplemented`). See docs/s3.md and docs/s3-reference.md.
* **Check before the write**: `POST /v1/stores/{store}/objects/{key}?link` with `{sha256, size}` makes the key the bytes that the tenant's store keeps already, sending nothing (a store with `dedup: "tenant"`); 404 `no_such_content`, 409 `dedup_not_tenant`.
* **A Go client**, `github.com/zystem/blobgate/client` (`Put`, `Get`, `Stat`, `Delete`, `List`, `ListAll`, `Link`, `PutOrLink`). See docs/go-client.md.
* `Content-MD5` of a write is checked (400 `md5_mismatch`; `BadDigest` in S3); `cmd/bench -dedup`.
* Fuzz targets for the signature and the chunked body of the S3 door; a test that kills the whole program with SIGKILL during deduplicating writes.

### Changed
* **The `ETag` of an object written in one call is the MD5 of its bytes**, as in S3; that of an object written in parts, or by an earlier release, is `"<hex>-<blocks>"`. Every object that was written before this release has a new ETag once
  (a cache that revalidates with `If-None-Match` fetches it once more). The same bytes now have the same ETag in a store that seals (before, each sealed write was a new version).
* The schema gains the columns `md5` (`storage_objects`, `storage_sets`), `scope` and `digest` (`storage_sets`), added at start.
* The read of an object asks the database once, not twice, for an object that points to a set.

### Fixed
* The listing named another version (`ETag`) than a read for an object that points to a set of blocks (0.5.0, `dedup` on), so that a client that lists and then reads with `If-Match` (the AWS CLI's `sync`) refused the object.

## [0.5.0] - 2026-11-14

### Added
* Deduplication: the store setting `dedup` (`""`, `"tenant"`, `"store"`); objects with the same bytes keep one set of blocks, counted in `storage_sets` in the transaction of the object that takes or gives the reference;
  sets with no reference are removed by the worker. Sealed stores seal such blocks convergently. `GET /v1/admin/stores/{name}:usage` shows `dedup`; metrics `blobgate_dedup_objects_total`,
  `blobgate_dedup_saved_bytes_total`, `blobgate_sets_removed_total`. See docs/deduplication.md.

### Changed
* The schema gains `storage_sets` and the column `cid` of `storage_objects`, added at start. Nothing changes for a store that does not set `dedup`.

## [0.4.0] - 2026-11-13

### Added
* Listing: `GET /v1/stores/{store}/objects` with `prefix`, `limit`, `after` (cursor), `delimiter` (folders) and `trash`; a tenant sees only its own keys.
* Usage and quotas per tenant and store: `GET /v1/stores/{store}/usage`, `GET /v1/admin/stores/{name}:usage`, `GET|PUT|DELETE /v1/admin/quotas[/{store}/{tenant}]`; a write over the limit is 507 `quota_exceeded`.
* Soft delete: the store setting `soft_delete_seconds`; a deleted object is kept in the trash, `POST ...?restore`, `DELETE ...?purge`, and the worker empties the trash. Crash point `delete:after-trash`.

### Changed
* With `soft_delete_seconds` above 0 a `DELETE` answers `{deleted, trash, restorable_until}`. Stores that do not set it behave as before.
* The schema gains `storage_quotas` and the column `deleted_at`, added by the program at start (nothing to do by hand; a downgrade is not supported: docs/upgrading.md).

## [0.3.0] - 2026-11-13

The program is no longer only the storage of one product: it is named and spoken to as a general blob storage service for many tenants, and it speaks plain HTTP. **Nothing that worked stops working**: the old
names of the settings, the old header, the old tokens and grants, and the old stored rows are still accepted (see "Names of the settings" in `docs/configuration.md`).

### Changed
* The settings are `BLOBGATE_<NAME>`; `CINIM_STORAGE_<NAME>` (and `CINIM_RQLITE_URL`, `CINIM_SHARD`, `CINIM_STORAGE_SHARDS`) still work, and the new one wins when both are set.
* A *shard* is now a *tenant*: its name is 1..64 of lowercase letters, digits, `-` and `_` (digits, as before, are fine); the header is `X-Blobgate-Tenant` (`X-Cinim-Shard` still works); `blobgate token`
  makes `v2` tokens and grants `g2` under a domain of the program's own; `v1` and `g1` are still accepted.
* Secrets in the database are sealed as `v3.` under a key of the program's own domain; `v2.` rows are still opened and are sealed again when their store is saved.
* The refusal for want of room ends with a general sentence; `BLOBGATE_FULL_HINT` replaces it with the operator's (the old text named the retention settings of CiNim).
* A range that is past the end of the object is 416 `range_not_satisfiable` with `Content-Range: bytes */<size>` (it was 400); a range is no longer limited to 256 MiB; a read with no `Range` is the whole object
  (it was 400 `range_required`).
* `X-Content-SHA256` is optional for an object (required for a part); an object may be of any length (`BLOBGATE_MAX_OBJECT_BYTES` limits it), of no bytes, and of unknown length (chunked). It was 8 MiB at most in one call.
* The chart: the Service and the Deployment are named after the release; the Secret key is `tenants` (`shards` of the first version is read too); `secrets.tenants` (`secrets.shards` is read too).

### Added
* Plain HTTP access for any client: `GET` of the whole object, `HEAD`, `ETag`, `Last-Modified`, `Accept-Ranges`, `Content-Range`, `If-None-Match` (304), `If-Match` (412), `Range: bytes=a-`, `bytes=-n`;
  `Content-Type` and `X-Blobgate-Meta-<name>` headers kept with the object (also at the beginning of a multipart upload); `If-None-Match: *` and `If-Match` on a write and a delete.

## [0.2.0] - 2026-11-13

### Added
* Secrets as files (`CINIM_STORAGE_*_FILE`), TLS on every port (`CINIM_STORAGE_TLS_CERT_FILE`, `CINIM_STORAGE_TLS_KEY_FILE`, TLS 1.2 or later, certificates read again when they change).
* Signed releases: the files, the image and the chart are signed keyless and have build provenance; the program is built statically and repeatably (the same bytes from the same source); a bill of materials is attached.
* Security documents (policy, threat model, assurance case, requirements), governance, contributing, roadmap, supported versions; CI gates (coverage of 80%, `staticcheck`, `gosec`, `govulncheck`, a repeatable build,
  DCO, dependency review, Scorecard, Trivy, fuzzing).

### Security
* Built with Go 1.26.11: 0.1.0 was built with Go 1.26.0, whose `net/http` has the vulnerability GO-2026-6859 (fixed in Go 1.26.11, found by `govulncheck`). Update from 0.1.0.

### Fixed
* The ids of backups made in one second now sort in the order they were made.
* The integer conversions that `gosec` flags (the id of a sealing key, the class of a status) are done with checks.

## [0.1.0] - 2026-11-13

The first release: the storage module of CiNim, rewritten in Go on rclone.

### Added
* Objects as blocks on the nodes of a store (a mirror of any servers rclone can talk to: FTP, WebDAV, SFTP, S3, a local disk), fixed by one row in rqlite; a block is never overwritten in place, and a read
  checks every block against its SHA-256.
* The HTTP API of the core, the port for step shims (grants), the admin API (`/v1/admin/stores`, `:check`, `:default`, `:reconcile`), described in OpenAPI and served at `/v1/openapi.yaml`.
* The repair queue, the check of the inventory (by size, or deep), the sweep of uploads that never ended, the lease of the replica that does them; the cleanup of a replaced or deleted generation is written
  down in the transaction that changes the row, so a process killed at any step leaves nothing that nobody knows of.
* A refusal with 507 `store_full` and words, before the write when the store says how much room it has and when the write fails for want of room when it does not.
* Sealing of the blocks of a store on the fly (AES-256-GCM, keys by id, rotation).
* Backup of the whole rqlite to nodes of its own and restore into an empty one (`blobgate backup`, `restore`, `verify`, `CINIM_STORAGE_RESTORE_ON_EMPTY`), also from an older backup.
* `blobgate validate` (what a node can do), `blobgate token`, Prometheus metrics, structured logs.
* The image (static, user 65532, a read-only root, linux/amd64 and linux/arm64), the Helm chart, the documents (README, reference, how-to, explanation, the speed against the Nim module).

### Known limits
See `docs/status.md`: a read holds a block in memory (75 MB peak measured against 47 MB of the Nim module), nodes were tested with SFTPGo, Garage and local directories, the case of names on a server that folds
case is not handled, the chart makes no bundled Garage or node.

[0.3.0]: https://github.com/zystem/blobgate/releases/tag/v0.3.0
[0.2.0]: https://github.com/zystem/blobgate/releases/tag/v0.2.0
[0.1.0]: https://github.com/zystem/blobgate/releases/tag/v0.1.0
