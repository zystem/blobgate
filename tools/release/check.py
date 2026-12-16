"""Checks of the release build (docs/verifying-releases.md). Python, not shell: the commands are started with argument lists and nothing is parsed from a command line.

  python3 -I tools/release/check.py clean        the working tree has no change and no file that git does not know
  python3 -I tools/release/check.py same [ARCH]  the program in the image is the same bytes as the program built for the archive (default: amd64 and arm64)
  python3 -I tools/release/check.py attest --repo OWNER/REPO --tag vX.Y.Z --bundle FILE --dist DIR [--oci oci://REF ...]
                                                 the attestation bundle of the release job names each archive and chart in DIR (by SHA-256); it is put next to each as <file>.intoto.jsonl;
                                                 `gh attestation verify` then passes for each file (from the bundle and from GitHub) and for each image and chart in --oci, made by release.yml of
                                                 this repository at this tag (Build L2: docs/verifying-releases.md); any failure fails

The flags of the program here are the ones of .github/workflows/release.yml and of the Dockerfile; if one of the three changes, this fails until the others follow.
"""
import base64
import glob
import hashlib
import json
import os
import pathlib
import shutil
import subprocess
import sys
import tempfile

VERSION = "ci"


def run(args, env=None, **kw):
    return subprocess.run(args, check=True, env=env, **kw)


def clean():
    out = run(["git", "status", "--porcelain", "--untracked-files=all"], capture_output=True, text=True).stdout
    if out.strip():
        print("the working tree is not clean, a release must be built from a commit as it is:\n" + out, file=sys.stderr)
        return 1
    print("the working tree is clean")
    return 0


def sha256(path):
    return hashlib.sha256(pathlib.Path(path).read_bytes()).hexdigest()


def same(arches):
    commit = os.environ.get("GITHUB_SHA") or run(["git", "rev-parse", "HEAD"], capture_output=True, text=True).stdout.strip()
    if len(commit) != 40:
        print("no commit", file=sys.stderr)
        return 1
    bad = 0
    with tempfile.TemporaryDirectory() as tmp:
        for arch in arches:
            archive = os.path.join(tmp, "archive-" + arch)
            image = os.path.join(tmp, "image-" + arch)
            env = dict(os.environ, CGO_ENABLED="0", GOOS="linux", GOARCH=arch)
            run(["go", "build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w -X main.version=" + VERSION + " -X main.commit=" + commit,
                 "-o", archive, "./cmd/blobgate"], env=env)
            run(["docker", "buildx", "build", "--platform", "linux/" + arch, "--build-arg", "VERSION=" + VERSION, "--build-arg", "REVISION=" + commit,
                 "--output", "type=local,dest=" + image, "."], stdout=subprocess.DEVNULL)
            a, b = sha256(archive), sha256(os.path.join(image, "blobgate"))
            print(arch, "archive", a, "image", b, "same" if a == b else "DIFFERENT")
            bad += a != b
    return 1 if bad else 0


def bundle_digests(bundle):
    """The SHA-256 of every subject that the attestation bundle (JSON lines) names."""
    found = set()
    for line in pathlib.Path(bundle).read_text().splitlines():
        if not line.strip():
            continue
        statement = json.loads(base64.b64decode(json.loads(line)["dsseEnvelope"]["payload"]))
        for subject in statement["subject"]:
            found.add(subject["digest"]["sha256"])
    return found


def gh_verify(subject, repo, tag, bundle=None):
    """`gh attestation verify` on one subject; the operand is never taken for an option."""
    if subject.startswith("-"):
        raise ValueError("not a file or an image: " + subject)
    args = ["gh", "attestation", "verify", subject, "-R", repo, "--signer-workflow", repo + "/.github/workflows/release.yml", "--source-ref", "refs/tags/" + tag]
    if bundle:
        args += ["--bundle", bundle]
    done = subprocess.run(args, capture_output=True, text=True)
    where = "from the bundle" if bundle else "from GitHub"
    print(("ok     " if done.returncode == 0 else "FAILED ") + subject + " (" + where + ")")
    if done.returncode != 0:
        print(done.stdout + done.stderr, file=sys.stderr)
    return done.returncode == 0


def attest(argv):
    opts = {"--repo": None, "--tag": None, "--bundle": None, "--dist": None}
    oci = []
    i = 0
    while i < len(argv):
        if argv[i] in opts and i + 1 < len(argv):
            opts[argv[i]] = argv[i + 1]
        elif argv[i] == "--oci" and i + 1 < len(argv):
            oci.append(argv[i + 1])
        else:
            return None
        i += 2
    if not all(opts.values()):
        return None
    repo, tag, bundle, dist = opts["--repo"], opts["--tag"], opts["--bundle"], opts["--dist"]
    if any(o.startswith("-") or not o.startswith("oci://") for o in oci):
        print("--oci takes oci://... references", file=sys.stderr)
        return 2
    files = sorted(glob.glob(os.path.join(dist, "*.tar.gz")) + glob.glob(os.path.join(dist, "blobgate-*.tgz")))
    if not files:
        print("no archive or chart in " + dist, file=sys.stderr)
        return 1
    named = bundle_digests(bundle)
    bad = 0
    for f in files:
        if sha256(f) not in named:
            print("FAILED " + f + ": the attestation bundle does not name this file", file=sys.stderr)
            bad += 1
            continue
        shutil.copyfile(bundle, f + ".intoto.jsonl")
        bad += not gh_verify(f, repo, tag, bundle=f + ".intoto.jsonl")
        bad += not gh_verify(f, repo, tag)
    for ref in oci:
        bad += not gh_verify(ref, repo, tag)
    return 1 if bad else 0


def main(argv):
    if argv[:1] == ["clean"] and len(argv) == 1:
        return clean()
    if argv[:1] == ["same"] and len(argv) <= 2 and (len(argv) == 1 or argv[1] in ("amd64", "arm64")):
        return same(argv[1:] or ["amd64", "arm64"])
    if argv[:1] == ["attest"]:
        code = attest(argv[1:])
        if code is not None:
            return code
    print(__doc__, file=sys.stderr)
    return 2


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
