"""Tests of tools/fuzz/run.py: python3 -I -m unittest discover -s tools/fuzz (no fuzzing is run)."""
import pathlib
import sys
import tempfile
import unittest
import xml.etree.ElementTree as ET

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import run  # noqa: E402


class Tests(unittest.TestCase):
    def test_targets_are_found_in_the_source(self):
        found = run.targets()
        for want in [("internal/api", "FuzzParseRange"), ("internal/auth", "FuzzVerifySigV4"), ("internal/layout", "FuzzEscape")]:
            self.assertIn(want, found)

    def test_results_xml(self):
        results = [
            {"pkg": "p", "name": "FuzzA", "code": 0, "took": 1.5, "log": "", "crashes": []},
            {"pkg": "p", "name": "FuzzB", "code": 1, "took": 2.0, "log": "boom", "crashes": ["abc"]},
        ]
        with tempfile.TemporaryDirectory() as d:
            path = pathlib.Path(d) / "results.xml"
            run.write_results(results, path)
            suite = ET.parse(path).getroot()
        self.assertEqual((suite.get("tests"), suite.get("failures")), ("2", "1"))
        cases = {c.get("name"): c for c in suite.findall("testcase")}
        self.assertIsNone(cases["FuzzA"].find("failure"))
        failure = cases["FuzzB"].find("failure")
        self.assertIn("abc", failure.get("message"))
        self.assertEqual(failure.text, "boom")

    def test_bad_arguments(self):
        for argv in ([], ["run"], ["run", "--time", "5", "--out", "x"], ["run", "--time", "5s"], ["x"]):
            self.assertEqual(run.main(argv), 2, argv)


if __name__ == "__main__":
    unittest.main()
