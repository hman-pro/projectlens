"""Unit checks for analyze.py on small synthetic reports (stdlib unittest)."""
import json
import os
import tempfile
import unittest

import analyze

CASES = {
    "eshop": """workspace: eshop
cases:
  - caller: m:a.cs:1
    expect: m:r.cs:10
    tags: [same-member, e001]
  - caller: m:a.cs:2
    expect: m:r.cs:20
    tags: [dev-tool, e002]
  - caller: m:a.cs:3
    expect: none
    tags: [not-http, e003]
  - caller: m:a.cs:4
    expect: m:r.cs:30
    tags: [external, e004]
""",
}

CAND = """workspace: eshop
cases:
  # call: GET x
  # m:r.cs:5   GET  /a  A
  # m:r.cs:10  GET  /b  B
  - caller: m:a.cs:1
  # call: GET y
  # m:r.cs:99  GET  /c  C
  - caller: m:a.cs:2
"""


def report(by_tag, oracle=False, placed=0):
    return {
        "workspace": "eshop",
        "totals": {"cases": 4, "stale": 0, "shortlist_recall": 0.5, "oracle": oracle, "oracle_placed": placed},
        "deciders": [{
            "name": "rules",
            "counts": {},
            "calibration": [{"lo": 0.5, "n": 3, "correct": 2}],
            "latency_p50_ms": 5, "latency_p95_ms": 9,
            "by_tag": by_tag,
        }],
    }


def write(base, name, obj):
    os.makedirs(os.path.join(base, "results"), exist_ok=True)
    with open(os.path.join(base, "results", name), "w") as f:
        json.dump(obj, f)


class Stats(unittest.TestCase):
    def test_wilson(self):
        lo, hi = analyze.wilson(8, 10)
        self.assertEqual((round(lo, 4), round(hi, 4)), (0.4902, 0.9433))
        self.assertEqual(analyze.wilson(0, 0), (0.0, 0.0))

    def test_sign_p(self):
        self.assertAlmostEqual(analyze.sign_p(7, 1), 18 / 256, places=4)
        self.assertEqual(round(analyze.sign_p(7, 1), 4), 0.0703)
        self.assertEqual(analyze.sign_p(0, 0), 1.0)
        self.assertEqual(analyze.sign_p(5, 5), 1.0)


class Data(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.base = self.tmp.name
        os.makedirs(os.path.join(self.base, "cases"))
        os.makedirs(os.path.join(self.base, "results", "logs"))
        with open(os.path.join(self.base, "cases", "eshop.yaml"), "w") as f:
            f.write(CASES["eshop"])
        with open(os.path.join(self.base, "results", "logs", "candidates-eshop.yaml"), "w") as f:
            f.write(CAND)
        # normal: e001 correct, e002 false_link, e003 correct_none, e004 missed (e004 stale-free)
        write(self.base, "rules-eshop.json", report({
            "e001": {"correct_link": 1}, "e002": {"wrong_link": 1},
            "e003": {"correct_none": 1}, "e004": {"missed": 1},
            "dev-tool": {"wrong_link": 1}}))
        write(self.base, "rules-oracle-eshop.json", report({
            "e001": {"correct_link": 1}, "e002": {"correct_link": 1},
            "e003": {"correct_none": 1}, "e004": {"correct_link": 1}}, oracle=True, placed=3))

    def tearDown(self):
        self.tmp.cleanup()

    def test_outcomes_from_by_tag(self):
        with open(os.path.join(self.base, "results", "rules-eshop.json")) as f:
            per = analyze.case_outcomes(json.load(f))
        self.assertEqual(per, {"e001": "correct_link", "e002": "wrong_link",
                               "e003": "correct_none", "e004": "missed"})

    def test_cases(self):
        cases = analyze.load_cases(self.base)
        self.assertEqual(cases["e003"]["kind"], "none")
        self.assertEqual(cases["e001"]["kind"], "link")
        self.assertEqual(cases["e001"]["workspace"], "eshop")
        self.assertIn("dev-tool", cases["e002"]["tags"])

    def test_row(self):
        cases = analyze.load_cases(self.base)
        per = {"e001": "correct_link", "e002": "wrong_link", "e003": "correct_none", "e004": "missed"}
        r = analyze.row_stats(per, cases)
        self.assertEqual((r["n"], r["CL"], r["WL"], r["FL"], r["MS"], r["CN"], r["ER"]), (4, 1, 1, 0, 1, 1, 0))
        self.assertEqual(r["precision"][0], 0.5)       # 1 / (1 + 1)
        self.assertAlmostEqual(r["recall"][0], 1 / 3)  # 1 of 3 scored link cases

    def test_ranks(self):
        cases = analyze.load_cases(self.base)
        ranks = analyze.compute_ranks(self.base, cases)
        self.assertEqual(ranks["e001"], "1")   # expect is second endpoint line
        self.assertEqual(ranks["e002"], "-")   # expect absent from shortlist
        self.assertEqual(ranks["e003"], "n/a")

    def test_shortlist_split_counts_scored_only(self):
        cases = analyze.load_cases(self.base)
        # e004 is stale (not scored): it must not enter the denominators
        per = {"e001": "correct_link", "e002": "wrong_link", "e003": "correct_none"}
        runs = {("rules", False): {"eshop": report({t: {o: 1} for t, o in per.items()})}}
        lines = analyze.section_shortlist(runs, cases, {"e001": "1", "e002": "-", "e003": "n/a", "e004": "-"})
        self.assertIn("| rules | 1/1 | 0/0 | 0/1 |", lines)

    def test_unavailable_report_is_flagged_and_excluded(self):
        cases = analyze.load_cases(self.base)
        bad = report({})
        bad["deciders"][0]["available"] = False
        runs = {("nimble", False): {"eshop": bad}}
        self.assertEqual(analyze.problems(runs[("nimble", False)], cases), ["eshop: decider unavailable"])
        self.assertEqual(analyze.complete_runs(runs, cases), {})
        self.assertIn("- nimble: eshop: decider unavailable", analyze.section_latency(runs, cases))

    def test_conflicting_outcomes_fail_loudly(self):
        with self.assertRaises(SystemExit):
            analyze.case_outcomes(report({"e001": {"correct_link": 1, "missed": 1}}))

    def test_duplicate_or_missing_id_fails(self):
        with open(os.path.join(self.base, "cases", "dup.yaml"), "w") as f:
            f.write("workspace: x\ncases:\n  - caller: m:z.cs:1\n    expect: none\n    tags: [e001]\n")
        with self.assertRaises(SystemExit):
            analyze.load_cases(self.base)

    def test_report_written(self):
        analyze.write_ranks(self.base)
        path = analyze.write_results(self.base)
        with open(path) as f:
            text = f.read()
        self.assertIn("rules (oracle)", text)
        self.assertIn("Without dev-tool", text)
        self.assertIn("0.0703", analyze.fmt_p(analyze.sign_p(7, 1)))


if __name__ == "__main__":
    unittest.main()
