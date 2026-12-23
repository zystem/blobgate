"""The one entry point of the fuzzing of this repository (docs/fuzzing.md). Every runner calls it the same way:

  python3 -I tools/fuzz.py --seconds N --corpus DIR --crashes DIR [--cache DIR] --junit FILE [--only NAME ...]
  python3 -I tools/fuzz.py list

It fuzzes every `func FuzzXxx(f *testing.F)` of the repository for N seconds in all, divided among the targets (not less than one second each).
  --corpus DIR   a folder that outlives the run: DIR/<package with _ for />.<Target>/ for each target. A folder with nothing in it is seeded from the repository
                 (testdata/fuzz/<Target>/ of the package). Before the fuzzing it is copied into the cache of the go tool, after it the cache is copied back.
  --crashes DIR  each input that failed is written to DIR/<package>.<Target>/. The inputs already there are replayed first, and so are those of the repository
                 (`go test` does that): a target with an input that still fails does not fuzz, and fails.
  --cache DIR    optional; a folder that outlives the run but may be wiped at any time (a wiped cache only makes the next run slower). The Go build cache
                 (GOCACHE) and the module cache (GOMODCACHE) are put there and nowhere else, never into --corpus or HOME. The modules are fetched once, before the fuzzing
                 starts (`go mod download`, the one step that uses the network); the fuzzing is run with GOPROXY=off. Without it the caches of the go tool are used as they are
                 and the modules must be in the module cache already.
  --junit FILE   one test case for each target, with the properties seconds_requested, seconds_measured, execs and corpus_files.
The exit code is 0 only when no target failed and each one measured at least 90 % of its seconds. The program uses no network during the fuzzing (GOPROXY=off), no secret and no folder
but the ones given (and, without --cache, the cache of the go tool). Python, not shell: the go tool is started
with an argument list. The go tool prints the time and the number of runs only as text (`fuzz: elapsed: 20s, execs: 123456`), and that line is the one thing read from it.
"""
import os
import pathlib
import re
import shutil
import subprocess
import sys
import time
import xml.etree.ElementTree as ET

ROOT = pathlib.Path(__file__).resolve().parents[1]
TARGET = re.compile(r"^func (Fuzz\w+)\(\w+ \*testing\.F\)", re.M)
PROGRESS = re.compile(r"fuzz: elapsed: (?:(\d+)h)?(?:(\d+)m)?(\d+)s, execs: (\d+)")  # the go tool prints 1m3s, 1h2m3s after the first minute


def progress(text):
    """The seconds and the runs of the last progress line of the go tool, or None."""
    last = PROGRESS.findall(text)
    if not last:
        return None
    h, m, s, execs = last[-1]
    return int(h or 0) * 3600 + int(m or 0) * 60 + int(s), int(execs)
MODULE = re.compile(r"^module\s+(\S+)", re.M)
ENOUGH = 0.9  # of its seconds a target must have measured


def targets():
    found = []
    for path in sorted(ROOT.rglob("*_test.go")):
        if any(part in ("build", "testdata", "node_modules") or part.startswith(".") for part in path.relative_to(ROOT).parts):
            continue
        for name in TARGET.findall(path.read_text()):
            found.append((path.parent.relative_to(ROOT).as_posix(), name))
    return sorted(set(found))


def key(pkg, name):
    """The folder name of a target in the corpus and the crashes: two packages have a FuzzOpen."""
    return pkg.replace("/", "_") + "." + name


def files(d):
    return {p for p in d.iterdir() if p.is_file()} if d.is_dir() else set()


def copy_new(src, dst):
    """Copies the files of src that dst does not have (a file of the go tool is named by the hash of its content)."""
    if not files(src):
        return
    dst.mkdir(parents=True, exist_ok=True)
    for f in files(src):
        if not (dst / f.name).exists():
            shutil.copyfile(f, dst / f.name)


def split(seconds, n):
    return max(1, seconds // n)


def go_env(cache, fetching):
    """The environment of the go tool: the caches under --cache when it is given, and no network unless the modules are being fetched."""
    env = dict(os.environ, GOFLAGS="-mod=readonly")
    if cache is not None:
        env.update(GOCACHE=str(cache / "go-build"), GOMODCACHE=str(cache / "go-mod"))
    if not fetching:
        env["GOPROXY"] = "off"
    return env


def go(args, timeout, cache=None, fetching=False):
    return subprocess.run(["go", *args], cwd=ROOT, env=go_env(cache, fetching), capture_output=True, text=True, timeout=timeout)


def cache_dir(pkg, name, cache=None):
    cache = pathlib.Path(go(["env", "GOCACHE"], 60, cache).stdout.strip())
    module = MODULE.search((ROOT / "go.mod").read_text()).group(1)
    return cache / "fuzz" / (module + "/" + pkg if pkg != "." else module) / name


def fuzz_one(pkg, name, seconds, corpus, crashes, cache=None):
    """Replays what is saved, fuzzes, and returns a dict of what happened."""
    k = key(pkg, name)
    mine, found = corpus / k, crashes / k
    testdata = ROOT / pkg / "testdata" / "fuzz" / name
    r = {"pkg": pkg, "name": name, "requested": seconds, "measured": 0, "execs": 0, "problem": "", "kind": "", "log": "", "crashes": []}
    if not files(mine):
        copy_new(testdata, mine)
    made = not testdata.exists()  # the go tool makes the folder when it saves a crash; it is taken away when it is left empty
    planted = sorted(f.name for f in files(found) if not (testdata / f.name).exists())
    copy_new(found, testdata)  # an input that crashed an earlier run is replayed with the others by `go test`
    try:
        replay = go(["test", "-run", "^" + name + "$", "./" + pkg], seconds + 600, cache)
        if replay.returncode != 0:
            r.update(kind="failure", problem="an input that is saved fails (replay)", log=(replay.stdout + replay.stderr)[-4000:])
            return r
        before = files(testdata)
        gocache = cache_dir(pkg, name, cache)
        copy_new(mine, gocache)
        run = go(["test", "-run", "^$", "-fuzz", "^" + name + "$", "-fuzztime", "%ds" % seconds, "./" + pkg], seconds + 600, cache)
        r["log"] = (run.stdout + run.stderr)[-4000:]
        got = progress(run.stdout + run.stderr)
        if got:
            r["measured"], r["execs"] = got
        for f in sorted(files(testdata) - before):
            found.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(f, found / f.name)
            f.unlink()  # nothing stays outside the given folders
            r["crashes"].append(f.name)
        copy_new(gocache, mine)  # the go tool keeps the inputs that found new coverage; there is no merge step for it
        if run.returncode != 0:
            r.update(kind="failure", problem="the target failed (exit %d); crashing inputs: %s" % (run.returncode, ", ".join(r["crashes"]) or "none saved"))
        elif r["measured"] < ENOUGH * seconds:
            r.update(kind="error", problem="measured %d s of %d s" % (r["measured"], seconds))
    except subprocess.TimeoutExpired:
        r.update(kind="error", problem="did not end in time")
    finally:
        for name_ in planted:  # what was put there for the replay is taken away: only a reviewed pull request puts a crash into the repository
            (testdata / name_).unlink(missing_ok=True)
        if made and testdata.is_dir() and not files(testdata):
            testdata.rmdir()
    return r


def write_junit(results, corpus, path):
    bad = [r for r in results if r["kind"]]
    suite = ET.Element("testsuite", name="fuzz", tests=str(len(results)), failures=str(sum(r["kind"] == "failure" for r in results)),
                       errors=str(sum(r["kind"] == "error" for r in results)), time="%.1f" % sum(r["measured"] for r in results))
    for r in results:
        case = ET.SubElement(suite, "testcase", classname=r["pkg"], name=r["name"], time="%.1f" % r["measured"])
        props = ET.SubElement(case, "properties")
        for k, v in (("seconds_requested", r["requested"]), ("seconds_measured", r["measured"]), ("execs", r["execs"]),
                     ("corpus_files", len(files(corpus / key(r["pkg"], r["name"]))))):
            ET.SubElement(props, "property", name=k, value=str(v))
        if r["kind"]:
            ET.SubElement(case, r["kind"], message=r["problem"]).text = r["log"]
    ET.indent(suite)
    path.parent.mkdir(parents=True, exist_ok=True)
    ET.ElementTree(suite).write(path, encoding="utf-8", xml_declaration=True)
    return not bad


def inside(a, b):
    """True when a is b or is under b."""
    a, b = a.resolve(), b.resolve()
    return a == b or b in a.parents


def run(seconds, corpus, crashes, junit, only, cache=None):
    found = [t for t in targets() if not only or t[1] in only]
    if not found:
        print("no fuzz target found", file=sys.stderr)
        return 1
    if cache is not None and (inside(corpus, cache) or inside(cache, corpus)):
        print("--cache and --corpus must be two folders, neither inside the other: a cache is wiped, a corpus is kept", file=sys.stderr)
        return 2
    corpus.mkdir(parents=True, exist_ok=True)
    crashes.mkdir(parents=True, exist_ok=True)
    if cache is not None:  # the one step that uses the network: the modules of go.sum, before the fuzzing
        cache.mkdir(parents=True, exist_ok=True)
        fetched = go(["mod", "download"], 1800, cache, fetching=True)
        if fetched.returncode != 0:
            print("go mod download failed:\n" + (fetched.stdout + fetched.stderr)[-2000:], file=sys.stderr)
            return 1
    each = split(seconds, len(found))
    results = []
    for pkg, name in found:
        r = fuzz_one(pkg, name, each, corpus, crashes, cache)
        results.append(r)
        print("%-5s %s %s %d/%d s, %d runs" % (r["kind"].upper() or "ok", pkg, name, r["measured"], r["requested"], r["execs"]), flush=True)
        if r["kind"]:
            print(r["problem"] + "\n" + r["log"], file=sys.stderr)
    good = write_junit(results, corpus, junit)
    print("%d targets, %d s asked in all, %d failed" % (len(results), each * len(results), sum(bool(r["kind"]) for r in results)))
    return 0 if good else 1


def main(argv):
    if argv == ["list"]:
        for pkg, name in targets():
            print(pkg, name)
        return 0
    opts, only, i = {}, [], 0
    while i + 1 < len(argv):
        if argv[i] in ("--seconds", "--corpus", "--crashes", "--junit", "--cache"):
            opts[argv[i]] = argv[i + 1]
        elif argv[i] == "--only":
            only.append(argv[i + 1])
        else:
            break
        i += 2
    if i == len(argv) and {"--seconds", "--corpus", "--crashes", "--junit"} <= set(opts) and opts["--seconds"].isdigit() and int(opts["--seconds"]) > 0:
        cache = pathlib.Path(opts["--cache"]).resolve() if "--cache" in opts else None  # the go tool runs in the repository: GOMODCACHE must be absolute
        return run(int(opts["--seconds"]), pathlib.Path(opts["--corpus"]), pathlib.Path(opts["--crashes"]), pathlib.Path(opts["--junit"]), only, cache)
    print(__doc__, file=sys.stderr)
    return 2


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
