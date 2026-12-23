"""Checks of the release build (docs/verifying-releases.md). Python, not shell: the commands are started with argument lists and nothing is parsed from a command line.

  python3 -I tools/release/check.py clean        the working tree has no change and no file that git does not know
  python3 -I tools/release/check.py same [ARCH]  the program in the image is the same bytes as the program built for the archive (default: amd64 and arm64)

The provenance, the signatures and their check at the end of a release are made by zystem/ci (release-program.yml), not here.

The flags of the program here are the ones of .github/workflows/release.yml and of the Dockerfile; if one of the three changes, this fails until the others follow.
"""
import hashlib
import os
import pathlib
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


def main(argv):
    if argv[:1] == ["clean"] and len(argv) == 1:
        return clean()
    if argv[:1] == ["same"] and len(argv) <= 2 and (len(argv) == 1 or argv[1] in ("amd64", "arm64")):
        return same(argv[1:] or ["amd64", "arm64"])
    print(__doc__, file=sys.stderr)
    return 2


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
