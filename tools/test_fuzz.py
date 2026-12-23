"""Tests of tools/fuzz.py: python3 -I -m unittest discover -s tools -p 'test_fuzz.py'. One real fuzz run of two seconds is part of them (the go tool is needed)."""
import importlib.util
import pathlib
import subprocess
import sys
import tempfile
import unittest
import unittest.mock
import xml.etree.ElementTree as ET

HERE = pathlib.Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location("fuzz_entry", HERE / "fuzz.py")
fuzz = importlib.util.module_from_spec(spec)
spec.loader.exec_module(fuzz)


def result(**kw):
    r = {"pkg": "p", "name": "FuzzA", "requested": 10, "measured": 10, "execs": 5, "problem": "", "kind": "", "log": "", "crashes": []}
    r.update(kw)
    return r


class Tests(unittest.TestCase):
    def test_targets_are_found_in_the_source(self):
        found = fuzz.targets()
        for want in [("internal/api", "FuzzParseRange"), ("internal/auth", "FuzzVerifySigV4"), ("internal/layout", "FuzzEscape")]:
            self.assertIn(want, found)

    def test_two_packages_have_their_own_folder(self):
        self.assertNotEqual(fuzz.key("internal/seal", "FuzzOpen"), fuzz.key("internal/store", "FuzzOpen"))

    def test_the_seconds_are_divided_and_never_below_one(self):
        self.assertEqual((fuzz.split(300, 15), fuzz.split(10, 15), fuzz.split(3600, 4)), (20, 1, 900))

    def test_junit_has_the_properties_and_the_verdict(self):
        with tempfile.TemporaryDirectory() as d:
            d = pathlib.Path(d)
            (d / "corpus" / "p.FuzzA").mkdir(parents=True)
            (d / "corpus" / "p.FuzzA" / "x").write_text("1")
            rs = [result(), result(name="FuzzB", kind="failure", problem="boom", log="log"), result(name="FuzzC", kind="error", problem="measured 1 s of 10 s")]
            self.assertFalse(fuzz.write_junit(rs, d / "corpus", d / "out" / "j.xml"))
            suite = ET.parse(d / "out" / "j.xml").getroot()
        self.assertEqual((suite.get("tests"), suite.get("failures"), suite.get("errors")), ("3", "1", "1"))
        cases = {c.get("name"): c for c in suite.findall("testcase")}
        props = {p.get("name"): p.get("value") for p in cases["FuzzA"].find("properties")}
        self.assertEqual(props, {"seconds_requested": "10", "seconds_measured": "10", "execs": "5", "corpus_files": "1"})
        self.assertEqual(cases["FuzzB"].find("failure").text, "log")
        self.assertIsNotNone(cases["FuzzC"].find("error"))

    def test_a_clean_run_is_a_pass(self):
        with tempfile.TemporaryDirectory() as d:
            self.assertTrue(fuzz.write_junit([result()], pathlib.Path(d), pathlib.Path(d) / "j.xml"))

    def test_bad_arguments(self):
        ok = ["--seconds", "5", "--corpus", "c", "--crashes", "k", "--junit", "j"]
        for argv in ([], ok[:-2], ["--seconds", "0"] + ok[2:], ["--seconds", "5s"] + ok[2:], ok + ["--x", "y"], ["x"]):
            self.assertEqual(fuzz.main(argv), 2, argv)

    def test_progress_lines_after_the_first_minute(self):
        # the go tool prints 59s, then 1m0s, 1m3s, 1h2m3s: only the first form was read, so a long run measured 59 s
        for line, want in [("fuzz: elapsed: 59s, execs: 7 (1/sec)", (59, 7)), ("fuzz: elapsed: 1m3s, execs: 9", (63, 9)), ("fuzz: elapsed: 1m0s, execs: 9", (60, 9)),
                           ("fuzz: elapsed: 1h2m3s, execs: 11", (3723, 11)), ("fuzz: elapsed: 2h0m0s, execs: 5", (7200, 5))]:
            self.assertEqual(fuzz.progress("fuzz: elapsed: 0s, execs: 0\n" + line + "\nPASS"), want, line)
        self.assertIsNone(fuzz.progress("no progress here"))

    def test_the_environment_of_the_go_tool(self):
        with unittest.mock.patch.dict("os.environ"):
            for k in ("GOPROXY", "GOCACHE", "GOMODCACHE"):
                __import__("os").environ.pop(k, None)
            cache = pathlib.Path("/c")
            plain = fuzz.go_env(None, False)
            self.assertEqual((plain["GOPROXY"], "GOCACHE" in plain, "GOMODCACHE" in plain), ("off", False, False))
            under = fuzz.go_env(cache, False)
            self.assertEqual((under["GOPROXY"], under["GOCACHE"], under["GOMODCACHE"]), ("off", "/c/go-build", "/c/go-mod"))
            self.assertNotIn("GOPROXY", fuzz.go_env(cache, True))  # the one step that fetches the modules

    def test_the_cache_and_the_corpus_are_two_folders(self):
        with tempfile.TemporaryDirectory() as d:
            d = pathlib.Path(d)
            base = ["--seconds", "5", "--crashes", str(d / "k"), "--junit", str(d / "j.xml")]
            for corpus, cache in ((d / "a", d / "a"), (d / "a", d / "a" / "x"), (d / "a" / "x", d / "a")):
                self.assertEqual(fuzz.main(base + ["--corpus", str(corpus), "--cache", str(cache)]), 2, (corpus, cache))
            self.assertEqual(fuzz.main(base + ["--corpus", str(d / "a"), "--cache"]), 2)
            self.assertFalse((d / "a").exists())  # nothing is made before the check

    def test_a_real_run_of_one_target(self):
        with tempfile.TemporaryDirectory() as d:
            d = pathlib.Path(d)
            argv = [sys.executable, "-I", str(HERE / "fuzz.py"), "--seconds", "3", "--corpus", str(d / "c"), "--crashes", str(d / "k"), "--junit", str(d / "j.xml"), "--only", "FuzzEscape"]
            done = subprocess.run(argv, capture_output=True, text=True)
            self.assertEqual(done.returncode, 0, done.stdout + done.stderr)
            case = ET.parse(d / "j.xml").getroot().find("testcase")
            props = {p.get("name"): int(p.get("value")) for p in case.find("properties")}
            self.assertEqual(props["seconds_requested"], 3)
            self.assertGreaterEqual(props["seconds_measured"], 3)
            self.assertGreater(props["execs"], 0)
            self.assertGreater(props["corpus_files"], 0)
            self.assertEqual(list((d / "k").iterdir()), [])

    def test_a_relative_cache_is_made_absolute(self):
        # the go tool refuses a relative GOMODCACHE ("GOMODCACHE entry is relative; must be absolute path"); the caches are given relative to the folder the runner started in
        with tempfile.TemporaryDirectory() as d:
            d = pathlib.Path(d).resolve()
            argv = [sys.executable, "-I", str(HERE / "fuzz.py"), "--seconds", "3", "--corpus", "c", "--crashes", "k", "--cache", "cache", "--junit", "j.xml", "--only", "FuzzEscape"]
            done = subprocess.run(argv, cwd=d, capture_output=True, text=True)
            self.assertEqual(done.returncode, 0, done.stdout + done.stderr)
            case = ET.parse(d / "j.xml").getroot().find("testcase")
            self.assertIsNone(case.find("failure"))
            self.assertIsNone(case.find("error"))
            props = {p.get("name"): int(p.get("value")) for p in case.find("properties")}
            self.assertGreaterEqual(props["seconds_measured"], 3)
            self.assertGreater(props["execs"], 0)
            self.assertTrue((d / "cache" / "go-mod").is_dir() and (d / "cache" / "go-build").is_dir())  # the caches are under the cache, not in the repository


if __name__ == "__main__":
    unittest.main()
