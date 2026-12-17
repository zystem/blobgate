# Verifying a release

How-to page. A release has a binary for linux/amd64 and linux/arm64, an image, a chart, a bill of materials and signatures. Nothing here needs a key of the project: the signatures are **keyless**, bound to the identity of
the release workflow in this repository, and recorded in the public Sigstore log. There is no private key of the project to lose or to publish, and no key to fetch: the public side is the identity named below.

The identity to expect: `https://github.com/zystem/blobgate/.github/workflows/release.yml@refs/tags/vX.Y.Z`, issued by `https://token.actions.githubusercontent.com`.

## The binary

Download `blobgate_X.Y.Z_linux_<arch>.tar.gz`, `checksums.txt` and their `.sigstore.json` from the [release](https://github.com/zystem/blobgate/releases), then:

```bash
sha256sum -c checksums.txt --ignore-missing
cosign verify-blob --bundle checksums.txt.sigstore.json \
  --certificate-identity "https://github.com/zystem/blobgate/.github/workflows/release.yml@refs/tags/vX.Y.Z" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com checksums.txt
gh attestation verify blobgate_X.Y.Z_linux_amd64.tar.gz -R zystem/blobgate
```

The first line checks the files against the list, the second that the list was signed by the workflow, the third the build provenance (which commit, which workflow).

The third command prints (2026-12-17, against the release 0.19.4; the lines about the policy are kept, nothing else is cut):

```
Loaded digest sha256:7f2ba594c47139f511ad1e4b9f3b1f9e62e3f0a9ea2084a2eee5034b2b464911 for file://blobgate_0.19.4_linux_amd64.tar.gz
Loaded 1 attestation from GitHub API

The following policy criteria will be enforced:
- Predicate type must match:................ https://slsa.dev/provenance/v1
- Source Repository Owner URI must match:... https://github.com/zystem
- Source Repository URI must match:......... https://github.com/zystem/blobgate
- Subject Alternative Name must match regex: (?i)^https://github\.com/zystem/blobgate/
- OIDC Issuer must match:................... https://token.actions.githubusercontent.com

✓ Verification succeeded!

The following 1 attestation matched the policy criteria

- Attestation #1
  - Build repo:..... zystem/blobgate
  - Build workflow:. .github/workflows/release.yml@refs/tags/v0.19.4
  - Signer repo:.... zystem/blobgate
  - Signer workflow: .github/workflows/release.yml@refs/tags/v0.19.4
```

When `gh` is not at a terminal it prints nothing and only the exit code (0) tells; add `--format json` to read the result.

## The provenance (SLSA)

Every archive, the chart and the image has a signed provenance made by GitHub artifact attestations (`actions/attest-build-provenance`, in the release job that built it): the commit, the workflow and the tag, signed keyless and recorded in the public Sigstore log.
**The level is SLSA Build L2**: the provenance is made by the platform and signed with a key the build steps cannot reach, but the build runs in `release.yml` itself, whose steps this project controls. L3 would need the build in a reusable workflow that the project's own steps cannot change; that is **not set up and not claimed**.

From the release 0.19.4 on the attestation bundle is also a release asset next to each archive and chart, `<file>.intoto.jsonl` (one bundle that names every file; each copy is the same), so that it can be checked without a call to GitHub:

```bash
gh attestation verify blobgate_X.Y.Z_linux_amd64.tar.gz -R zystem/blobgate --bundle blobgate_X.Y.Z_linux_amd64.tar.gz.intoto.jsonl
```

The release job runs `gh attestation verify` itself on every archive and the chart (from the bundle, and from GitHub), and on the image and the chart in the registry, with the workflow `release.yml` of this repository and the tag as the policy (`python3 -I tools/release/check.py attest`). A failure fails the release, after the image is pushed and before the release is created.

## The image and the chart

```bash
cosign verify ghcr.io/zystem/blobgate:X.Y.Z \
  --certificate-identity "https://github.com/zystem/blobgate/.github/workflows/release.yml@refs/tags/vX.Y.Z" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
gh attestation verify oci://ghcr.io/zystem/blobgate:X.Y.Z -R zystem/blobgate
```

The chart is `oci://ghcr.io/zystem/charts/blobgate`; verify it the same way with `cosign verify ghcr.io/zystem/charts/blobgate:X.Y.Z`.

## The tag

Tags are signed with the SSH key of the maintainer who made them, and show "Verified" on GitHub. To check one locally, put the signing keys in an allowed-signers file (the public keys of the maintainers are on their
GitHub accounts: `https://github.com/<login>.keys` for the keys, and the signing keys under Settings) and run `git -c gpg.ssh.allowedSignersFile=FILE tag -v vX.Y.Z`. The maintainers are listed in
[GOVERNANCE.md](../GOVERNANCE.md).

## The build is repeatable

The same source with the same Go version gives the same bytes: `CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags="-s -w -X main.version=X.Y.Z -X main.commit=<the commit of the tag>" ./cmd/blobgate` twice gives one SHA-256, and CI checks it on every change
(`reproducible` in `ci.yml`). Build it yourself with the Go version in `go.mod` and compare with the binary in the release (`blobgate version` prints the version and the commit it was built from).

**The program in the image is the same file as the one in the archive**, for each of `amd64` and `arm64`: the Dockerfile and the workflow use the same flags, and `python3 -I tools/release/check.py same` builds both and compares their SHA-256 (CI runs it on every change).
The commit is written by the build (`-X main.commit`), not by the stamp of the go tool: `-buildvcs=false`, because that stamp says `modified` for any file the build leaves in the folder (the release job writes `meta.json` and `dist/`), and the build of the image has no `.git`. `tools/release/check.py clean` stops a release that starts from a tree that is not clean.
Releases up to 0.19.0 have the stamp (`vcs.modified=true`, module version `+dirty`) in the archives and none in the image, so their two programs differ in those bytes (checked on 0.19.0, arm64: only the output of `go version -m` differed).

## What was run

The repeatable build and the checks of the workflows: run in CI. The commands above, against the release 0.2.0 (the first with signatures; 0.1.0 has the checksums only), on 2026-11-13: `sha256sum -c checksums.txt` passed for both archives; `gh attestation verify` passed (exit 0) for the amd64 archive and for the image; the image started and printed `blobgate 0.2.0`. `cosign verify` and `cosign verify-blob` were **not run** (cosign is not installed on the machine that made the release).

On 2026-12-16: `gh attestation verify` for the archives of the release 0.19.3 and for its image (by digest), with the workflow and the tag as the policy, passed (exit 0), and failed (exit 1) for a changed file, for the tag of another release and for an `--oci` that is not a reference. `tools/release/check.py attest` ran on those files, with the bundle from `gh attestation download` (it named the three files; the copies `<file>.intoto.jsonl` were made and passed). The release 0.19.3 was the last without the step in the release job.

On 2026-12-17, against the release 0.19.4 (downloaded into an empty folder): `sha256sum -c checksums.txt` passed for both archives; `cosign verify-blob` of `checksums.txt` with the identity above printed `Verified OK`; `gh attestation verify` passed (exit 0) for the amd64 archive from GitHub (the output above), and from the bundle `<file>.intoto.jsonl` for both archives and the chart; it failed (exit 1) for the amd64 archive with one byte added; it passed for the image by tag and by digest (`sha256:61711d677987f73d428787ecfd6859f2c576ee8a3871c363eb9085394796798f`). The first try on the image, made a few minutes after the release, returned 1 and its output was not kept; the next two tries passed, and the cause of the first is not known. The image printed `blobgate 0.19.4` and the commit of the tag. The step `python3 -I tools/release/check.py attest` ran in the release job and passed. **Not run**: the arm64 archive from GitHub (only from its bundle), and whether the check `Signed-Releases` of Scorecard counts the `.intoto.jsonl` assets. Scorecard runs on every push to `main` (`.github/workflows/scorecard.yml`); the run of 2026-12-17 21:18 UTC (commit `3a14d5d`, after the release) has no alert for `Signed-Releases`, open or fixed, and an alert exists only for a score below 10, so the score is 10 or the check did not report; the score itself was not read, and the releases before 0.19.4 have the `.sigstore.json` files, which that check counts too.
