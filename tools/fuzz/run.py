"""Runs every fuzz target of the repository and writes the verdict as JUnit XML (docs/fuzzing.md). Python, not shell: the compiler is started with an argument list and nothing is parsed from its text.

  python3 -I tools/fuzz/run.py run --time 30s --out DIR [--only NAME ...]   fuzz each target for that long; DIR gets results.xml and the inputs that crashed
  python3 -I tools/fuzz/run.py list                                          print the targets (package and name), found in the source files

A target is a `func FuzzXxx(f *testing.F)` in a `_test.go` file. The exit code is 1 when any target failed or none was found; results.xml says how long each really ran.
A crash is kept by the go tool in <package>/testdata/fuzz/<Target>/; it is copied to DIR/crashes/ and must be committed there, where `go test` replays it from then on.
"""
import pathlib
import re
import shutil
import subprocess
import sys
import time
import xml.etree.ElementTree as ET

ROOT = pathlib.Path(__file__).resolve().parents[2]
TARGET = re.compile(r"^func (Fuzz\w+)\(\w+ \*testing\.F\)", re.M)
DURATION = re.compile(r"^\d+(s|m|h)$")


def targets():
    found = []
    for path in sorted(ROOT.rglob("*_test.go")):
        if any(part in ("build", "testdata", "node_modules") or part.startswith(".") for part in path.relative_to(ROOT).parts):
            continue
        for name in TARGET.findall(path.read_text()):
            found.append((path.parent.relative_to(ROOT).as_posix(), name))
    return sorted(set(found))


def crash_files(pkg, name):
    d = ROOT / pkg / "testdata" / "fuzz" / name
    return {p for p in d.iterdir() if p.is_file()} if d.is_dir() else set()


def fuzz_one(pkg, name, duration, out):
    before = crash_files(pkg, name)
    start = time.monotonic()
    done = subprocess.run(["go", "test", "-run", "^$", "-fuzz", "^" + name + "$", "-fuzztime", duration, "./" + pkg], cwd=ROOT, capture_output=True, text=True)
    took = time.monotonic() - start
    new = sorted(crash_files(pkg, name) - before)
    for f in new:
        dest = out / "crashes" / pkg / name
        dest.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(f, dest / f.name)
    return done.returncode, took, done.stdout + done.stderr, [f.name for f in new]


def write_results(results, path):
    suite = ET.Element("testsuite", name="fuzz", tests=str(len(results)), failures=str(sum(1 for r in results if r["code"] != 0)), errors="0",
                       time="%.1f" % sum(r["took"] for r in results))
    for r in results:
        case = ET.SubElement(suite, "testcase", classname=r["pkg"], name=r["name"], time="%.1f" % r["took"])
        if r["code"] != 0:
            fail = ET.SubElement(case, "failure", message="the target failed (exit %d); crashing inputs: %s" % (r["code"], ", ".join(r["crashes"]) or "none saved"))
            fail.text = r["log"][-4000:]
    ET.indent(suite)
    ET.ElementTree(suite).write(path, encoding="utf-8", xml_declaration=True)


def run(duration, out, only):
    found = [t for t in targets() if not only or t[1] in only]
    if not found:
        print("no fuzz target found", file=sys.stderr)
        return 1
    out.mkdir(parents=True, exist_ok=True)
    results = []
    for pkg, name in found:
        code, took, log, crashes = fuzz_one(pkg, name, duration, out)
        results.append({"pkg": pkg, "name": name, "code": code, "took": took, "log": log, "crashes": crashes})
        print("%-4s %s %s %.0fs" % ("ok" if code == 0 else "FAIL", pkg, name, took))
        if code != 0:
            print(log[-4000:], file=sys.stderr)
    write_results(results, out / "results.xml")
    print("%d targets, %.0f s in all, %d failed" % (len(results), sum(r["took"] for r in results), sum(1 for r in results if r["code"] != 0)))
    return 1 if any(r["code"] != 0 for r in results) else 0


def main(argv):
    if argv == ["list"]:
        for pkg, name in targets():
            print(pkg, name)
        return 0
    if argv[:1] == ["run"]:
        opts, only, i = {}, [], 1
        while i + 1 < len(argv):
            if argv[i] in ("--time", "--out"):
                opts[argv[i]] = argv[i + 1]
            elif argv[i] == "--only":
                only.append(argv[i + 1])
            else:
                break
            i += 2
        if i == len(argv) and "--time" in opts and "--out" in opts and DURATION.match(opts["--time"]):
            return run(opts["--time"], pathlib.Path(opts["--out"]), only)
    print(__doc__, file=sys.stderr)
    return 2


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
