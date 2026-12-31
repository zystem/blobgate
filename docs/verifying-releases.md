# Verifying a release

How-to page. A release has a binary for linux/amd64 and linux/arm64, an image, a chart, a bill of materials and signatures. Nothing here needs a key of the project: the signatures are **keyless**, bound to the identity of
the release workflow in this repository, and recorded in the public Sigstore log. There is no private key of the project to lose or to publish, and no key to fetch: the public side is the identity named below.

The identity to expect from a release made from 0.20.0 on: the shared workflow `zystem/ci/.github/workflows/release-program.yml` (a reusable workflow of the zystem projects, called by `release.yml` here by commit hash), issued by `https://token.actions.githubusercontent.com`. The releases up to 0.19.4 were signed by `https://github.com/zystem/blobgate/.github/workflows/release.yml@refs/tags/vX.Y.Z` and have `checksums.txt` and a `.sigstore.json` for each file; the commands for them are in the history of this page. The commands below were run against the release 0.20.0, the first of the new form (2026-12-30); what was and was not run is at the end of this page.

## The binary

Download `blobgate_X.Y.Z_linux_<arch>.tar.gz`, `SHA256SUMS` and `SHA256SUMS.sigstore.json` from the [release](https://github.com/zystem/blobgate/releases), then:

```bash
sha256sum -c SHA256SUMS --ignore-missing
cosign verify-blob --bundle SHA256SUMS.sigstore.json \
  --certificate-identity-regexp '^https://github\.com/zystem/ci/\.github/workflows/release-program\.yml@' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com SHA256SUMS
gh attestation verify blobgate_X.Y.Z_linux_amd64.tar.gz -R zystem/blobgate \
  --signer-workflow zystem/ci/.github/workflows/release-program.yml
```

The first line checks the files against the list, the second that the list was signed by the shared workflow, the third the build provenance (which commit, which workflow). `SHA256SUMS` also lists the bill of materials (`blobgate-vX.Y.Z.spdx.json`).

## The provenance (SLSA)

Every archive, the chart and the image has a signed provenance made by GitHub artifact attestations (`actions/attest-build-provenance`, in the shared workflow): the commit, the workflow and the tag, signed keyless and recorded in the public Sigstore log. The archives and the chart also have an attestation of the bill of materials (SPDX).
**The level is SLSA Build L2**: the provenance is made by the platform and signed with a key the build steps cannot reach, but the files are built by the job `build` of `release.yml` in this repository, whose steps this project controls. L3 would need the build inside the reusable workflow; that is **not set up and not claimed**.

The attestation bundle is a release asset next to each archive and chart, `<file>.intoto.jsonl`, so that it can be checked without a call to GitHub:

```bash
gh attestation verify blobgate_X.Y.Z_linux_amd64.tar.gz -R zystem/blobgate --bundle blobgate_X.Y.Z_linux_amd64.tar.gz.intoto.jsonl \
  --signer-workflow zystem/ci/.github/workflows/release-program.yml
```

The shared workflow runs `gh attestation verify` itself on every file and every image, and `cosign verify-blob` on `SHA256SUMS`, before it publishes the release: a failure stops the release, after the image is pushed and before the release is created.

## The image and the chart

```bash
cosign verify ghcr.io/zystem/blobgate:X.Y.Z \
  --certificate-identity-regexp '^https://github\.com/zystem/ci/\.github/workflows/release-program\.yml@' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
gh attestation verify oci://ghcr.io/zystem/blobgate:X.Y.Z -R zystem/blobgate --signer-workflow zystem/ci/.github/workflows/release-program.yml
```

The chart is `oci://ghcr.io/zystem/charts/blobgate`; verify it the same way with `cosign verify ghcr.io/zystem/charts/blobgate:X.Y.Z`.

## The tag

Tags are signed with the SSH key of the maintainer who made them, and show "Verified" on GitHub. To check one locally, use the file [allowed_signers](allowed_signers) of this repository, which holds the public signing keys of both maintainers, and run `git -c gpg.ssh.allowedSignersFile=docs/allowed_signers tag -v vX.Y.Z`. **Not run**: no tag has been signed with the key of the second maintainer yet, so `git tag -v` has not been tried with it; the first tag of hers is to be checked before it is relied on. The maintainers are listed in
[GOVERNANCE.md](../GOVERNANCE.md).

## The build is repeatable

The same source with the same Go version gives the same bytes: `CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags="-s -w -X main.version=X.Y.Z -X main.commit=<the commit of the tag>" ./cmd/blobgate` twice gives one SHA-256, and CI checks it on every change
(`reproducible` in `ci.yml`). Build it yourself with the Go version in `go.mod` and compare with the binary in the release (`blobgate version` prints the version and the commit it was built from).

**The program in the image is the same file as the one in the archive**, for each of `amd64` and `arm64`: the Dockerfile and `release.yml` use the same flags, and `python3 -I tools/release/check.py same` builds both and compares their SHA-256 (CI runs it on every change).
The commit is written by the build (`-X main.commit`), not by the stamp of the go tool: `-buildvcs=false`, because that stamp says `modified` for any file the build leaves in the folder (the release job writes `meta.json` and `dist/`), and the build of the image has no `.git`. `tools/release/check.py clean` stops a release that starts from a tree that is not clean.
Releases up to 0.19.0 have the stamp (`vcs.modified=true`, module version `+dirty`) in the archives and none in the image, so their two programs differ in those bytes (checked on 0.19.0, arm64: only the output of `go version -m` differed).

## What was run

The repeatable build and the checks of the workflows: run in CI. The commands above, against the release 0.2.0 (the first with signatures; 0.1.0 has the checksums only), on 2026-11-13: `sha256sum -c checksums.txt` passed for both archives; `gh attestation verify` passed (exit 0) for the amd64 archive and for the image; the image started and printed `blobgate 0.2.0`. `cosign verify` and `cosign verify-blob` were **not run** (cosign is not installed on the machine that made the release).

On 2026-12-16: `gh attestation verify` for the archives of the release 0.19.3 and for its image (by digest), with the workflow and the tag as the policy, passed (exit 0), and failed (exit 1) for a changed file, for the tag of another release and for an `--oci` that is not a reference. `tools/release/check.py attest` ran on those files, with the bundle from `gh attestation download` (it named the three files; the copies `<file>.intoto.jsonl` were made and passed). The release 0.19.3 was the last without the step in the release job.

On 2026-12-17, against the release 0.19.4 (downloaded into an empty folder): `sha256sum -c checksums.txt` passed for both archives; `cosign verify-blob` of `checksums.txt` with the identity above printed `Verified OK`; `gh attestation verify` passed (exit 0) for the amd64 archive from GitHub (the output above), and from the bundle `<file>.intoto.jsonl` for both archives and the chart; it failed (exit 1) for the amd64 archive with one byte added; it passed for the image by tag and by digest (`sha256:61711d677987f73d428787ecfd6859f2c576ee8a3871c363eb9085394796798f`). The first try on the image, made a few minutes after the release, returned 1 and its output was not kept; the next two tries passed, and the cause of the first is not known. The image printed `blobgate 0.19.4` and the commit of the tag. The step `python3 -I tools/release/check.py attest` ran in the release job and passed. **Not run**: the arm64 archive from GitHub (only from its bundle), and whether the check `Signed-Releases` of Scorecard counts the `.intoto.jsonl` assets. Scorecard runs on every push to `main` (`.github/workflows/scorecard.yml`); the run of 2026-12-17 21:18 UTC (commit `3a14d5d`, after the release) has no alert for `Signed-Releases`, open or fixed, and an alert exists only for a score below 10, so the score is 10 or the check did not report; the score itself was not read, and the releases before 0.19.4 have the `.sigstore.json` files, which that check counts too.

On 2026-12-23 the workflow `release.yml` was changed to call `release-program.yml` of zystem/ci v0.1.2 (commit `39804df`). `actionlint` v1.7.12 reports nothing on it. The release 0.20.0 was the first made with it (see the next paragraph); the pre-release flag of GitHub is no longer set (see docs/release.md).

On 2026-12-30, against the release 0.20.0 (the tag `v0.20.0`, commit `f124d66`, downloaded into an empty folder; the workflow `release` passed, all its jobs including `sign, verify, publish`): the release has `blobgate_0.20.0_linux_{amd64,arm64}.tar.gz`, `blobgate-0.20.0.tgz` (the chart), `blobgate-v0.20.0.spdx.json`, `SHA256SUMS`, `SHA256SUMS.sigstore.json` and a `.intoto.jsonl` for each archive and the chart. `sha256sum -c SHA256SUMS` passed for the four files it lists; `cosign verify-blob` of `SHA256SUMS` with the identity above printed `Verified OK`; `gh attestation verify` with `--signer-workflow zystem/ci/.github/workflows/release-program.yml` passed (exit 0) for the amd64 archive from GitHub, for the arm64 archive and for the chart from their `.intoto.jsonl`, and failed (exit 1) for the amd64 archive with one byte added; `gh attestation verify oci://ghcr.io/zystem/blobgate:0.20.0` and `cosign verify` of the image and of the chart passed (exit 0). The image (digest `sha256:ed1c2537d2fe4fdb8086abc04482087d3f980fe3c74b6fceb10449866a857463`, linux/amd64 and linux/arm64) printed `blobgate 0.20.0` and the commit `f124d667fcba1438344002f10a2f552d067d5dec`, as did the amd64 archive; `helm show chart` said `version: 0.20.0`, `appVersion: 0.20.0`. GitHub shows the tag as Verified. `gh attestation verify` printed nothing when its output was captured to a file (the exit code was the result), so no output text is shown here. **Not run** (on 2026-12-30; the next paragraph runs the first two): the attestation of the image of arm64 and of the bill of materials, and a comparison of the program in the image with the one in the archive on these files; `git tag -v` with the key of the second maintainer (the tag is the owner's).

On 2026-12-30, after the merge of the pull request that recorded the checks above (commit `defd752`), Scorecard (run 52829675123) counted the new assets: `Signed-Releases` found the signature `SHA256SUMS.sigstore.json` and the provenance `blobgate-0.20.0.tgz.intoto.jsonl` in 0.20.0. The score is 8, not 10, because the three older releases among the last five (0.19.1, 0.19.2, 0.19.3) have signatures but no `.intoto.jsonl` (`does not have provenance`); they are not changed. Each new release moves the window by one, so the score is expected to be 10 after the releases 0.20.1, 0.20.2 and 0.20.3 (not run yet).

On 2026-12-31, on the files of the release 0.20.0 downloaded on 2026-12-30: `gh attestation verify` with `--signer-workflow zystem/ci/.github/workflows/release-program.yml` and `--predicate-type https://spdx.dev/Document/v2.3` (the bill of materials is SPDX-2.3) passed (exit 0) for both archives and for the chart, and failed (exit 1) with `https://spdx.dev/Document/v2.2`. The attestation of the image is of the digest of the whole image (the index, `sha256:ed1c2537d2fe4fdb8086abc04482087d3f980fe3c74b6fceb10449866a857463`) and passed (exit 0); for the digests of the single manifests of `amd64` (`sha256:f30d9eb9…`) and `arm64` (`sha256:0caec966…`) it failed (exit 1), as they have no attestation of their own, so the image of arm64 is covered through the index and not separately. The program in the image and the one in the archive are the same file: `blobgate` exported from the image (`crane export --platform`) and taken from the archive have one SHA-256, `0cb27d548f8d0d564248d76e580621f5cebacbe6ecfeaf94120d4f2ef2fd39e8` for `amd64` and `a84c50ad085d427e0d0b9849a32ead821fb0cedae9e37735c345acc7c9a9d8b5` for `arm64`.
