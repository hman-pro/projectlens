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


def case_entry(caller, expect, state, source, covered, size, outcome="missed"):
    return {"caller": caller, "expect": expect, "choice": "none", "score": None, "outcome": outcome, "tags": [],
            "path_state": state, "path_source": source, "covered": covered, "not_ruled_out": size}


class Spec010(unittest.TestCase):
    """Coverage, not-ruled-out sizes, depth recall and miss causes by path state."""

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.base = self.tmp.name
        os.makedirs(os.path.join(self.base, "cases"))
        os.makedirs(os.path.join(self.base, "results", "logs"))
        with open(os.path.join(self.base, "cases", "eshop.yaml"), "w") as f:
            f.write(CASES["eshop"])
        # e001 resolved + linked; e002 unresolved/parameter covered; e004 partial, not covered; e003 is a none case
        rep = report({"e001": {"correct_link": 1}, "e002": {"missed": 1}, "e003": {"correct_none": 1},
                      "e004": {"missed": 1}})
        rep["deciders"][0]["cases"] = [
            case_entry("m:a.cs:1", "m:r.cs:10", "resolved", "", True, 0, "correct_link"),
            case_entry("m:a.cs:2", "m:r.cs:20", "unresolved", "parameter", True, 4),
            case_entry("m:a.cs:3", "none", "unresolved", "local", False, 0, "correct_none"),
            case_entry("m:a.cs:4", "m:r.cs:30", "partial", "", False, 9),
        ]
        write(self.base, "rules-eshop.json", rep)
        with open(os.path.join(self.base, "results", "logs", "depth-eshop.yaml"), "w") as f:
            f.write("cases:\n  # m:r.cs:1 GET /a A\n  # m:r.cs:10 GET /b B\n  - caller: m:a.cs:1\n"
                    "  # path: partial\n  # m:r.cs:20 GET /c C\n  - caller: m:a.cs:2\n  - caller: m:a.cs:4\n")

    def tearDown(self):
        self.tmp.cleanup()

    def sections(self):
        cases = analyze.load_cases(self.base)
        return cases, analyze.load_runs(self.base)

    def test_percentile_is_nearest_rank(self):
        self.assertEqual(analyze.percentile([], 0.5), 0)
        self.assertEqual(analyze.percentile([1, 0], 0.5), 0)
        self.assertEqual(analyze.percentile([1, 0], 0.9), 1)
        self.assertEqual(analyze.percentile(list(range(10)), 0.9), 8)

    def test_coverage_counts_scored_link_cases_and_lists_unscored(self):
        cases, runs = self.sections()
        lines = analyze.section_coverage(runs, cases)
        self.assertIn("| eshop | 3 | 0 | 3 | 2 | 1 | 0 |", lines)   # none case e003 is not a link case
        self.assertIn("| all | 3 | 0 | 3 | 2 | 1 | |", lines)
        self.assertEqual(lines[-1], "Covered: 2 of 3 measured link cases (67%). Not covered: e004. "
                         "Excluded (wrongly matched on a resolved path): none.")

    def test_wrong_match_on_resolved_path_is_excluded_not_a_miss(self):
        cases, runs = self.sections()
        rep = runs[("rules", False)]["eshop"]
        rep["deciders"][0]["cases"][0]["covered"] = False
        rep["deciders"][0]["cases"][0]["wrong_rule_match_resolved"] = True
        lines = analyze.section_coverage(runs, cases)
        self.assertIn("| eshop | 3 | 1 | 2 | 1 | 1 | 0 |", lines)
        self.assertTrue(lines[-1].endswith("Excluded (wrongly matched on a resolved path): e001."))

    def test_unscored_link_case_is_reported_apart(self):
        cases, runs = self.sections()
        rep = runs[("rules", False)]["eshop"]
        rep["deciders"][0]["cases"] = [e for e in rep["deciders"][0]["cases"] if e["caller"] != "m:a.cs:4"]
        lines = analyze.section_coverage(runs, cases)
        self.assertIn("| eshop | 2 | 0 | 2 | 2 | 0 | 1 (e004) |", lines)

    def test_not_ruled_out_median_and_p90(self):
        cases, runs = self.sections()
        lines = analyze.section_not_ruled_out(runs, cases)
        self.assertIn("| eshop | 3 | 4 | 9 |", lines)       # sizes 0, 4, 9
        self.assertNotIn("host map", "\n".join(lines).split("\n\n")[-1])

    def test_not_ruled_out_with_host_map(self):
        cases, runs = self.sections()
        mapped = {"eshop": json.loads(json.dumps(runs[("rules", False)]["eshop"]))}
        for e in mapped["eshop"]["deciders"][0]["cases"]:
            e["not_ruled_out"] = 1
        lines = analyze.section_not_ruled_out(runs, cases, mapped)
        self.assertIn("| eshop | 3 | 4 | 9 | 1 | 1 |", lines)

    def test_depth_from_every_endpoint_candidates(self):
        analyze.write_ranks(self.base)
        cases, runs = self.sections()
        depth = analyze.read_ranks(self.base, "depth.tsv")
        self.assertEqual(depth["e001"], "1")
        lines = analyze.section_depth(runs, cases, depth)
        self.assertIn("| eshop | 3 | 1 | 2 | 2 | 2 | 2 | 2 | 2 | 1 |", lines)
        # e002 heads its own block (rank 0); e004 has no block entry for its endpoint (absent)
        self.assertEqual((depth["e002"], depth["e004"]), ("0", "-"))

    def test_depth_missing_skips(self):
        cases, runs = self.sections()
        self.assertIn("results/depth.tsv is missing", "\n".join(analyze.section_depth(runs, cases, None)))

    def test_path_state_causes(self):
        cases, runs = self.sections()
        lines = analyze.section_path_states(runs, cases, {"e001": "0", "e002": "30", "e004": "-"})
        self.assertIn("| resolved | 1 | 1 | 1 | 1 | 0 |", lines)
        self.assertIn("| unresolved / parameter | 1 | 0 | 0 | 1 | 0 |", lines)
        self.assertIn("| partial | 1 | 0 | 0 | 0 | 1 |", lines)

    def test_stale_note_when_runs_disagree(self):
        cases, runs = self.sections()
        other = json.loads(json.dumps(runs[("rules", False)]["eshop"]))
        other["totals"]["stale"] = 1
        runs[("nimble", False)] = {"eshop": other}
        self.assertTrue(analyze.section_stale_note(runs)[1].startswith("Note: stale counts differ between runs of eshop"))
        self.assertEqual(analyze.section_stale_note({("rules", False): runs[("rules", False)]}), [])

    def test_old_reports_without_keys_skip_sections(self):
        write(self.base, "rules-eshop.json", report({"e001": {"correct_link": 1}}))
        cases, runs = self.sections()
        self.assertIn("No rules report carries coverage keys", "\n".join(analyze.section_coverage(runs, cases)))

    def test_results_include_spec010(self):
        analyze.write_ranks(self.base)
        with open(analyze.write_results(self.base)) as f:
            text = f.read()
        self.assertIn("## Spec 010: honest callers", text)
        self.assertIn("### Recall by shortlist depth", text)


class Spec011(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.base = self.tmp.name
        os.makedirs(os.path.join(self.base, "cases"))
        os.makedirs(os.path.join(self.base, "results", "reextract"))
        with open(os.path.join(self.base, "cases", "eshop.yaml"), "w") as f:
            f.write(CASES["eshop"])

    def tearDown(self):
        self.tmp.cleanup()

    def rep(self, entries, **totals):
        r = report({})
        r["deciders"][0]["cases"] = entries
        t = {"value_sets": True, "link_cases": 3, "covered": 3, "not_fit_link_cases": 1,
             "wrong_rule_match_several": 0, "wrong_rule_match_resolved": 0}
        t.update(totals)
        r["totals"].update(t)
        return r

    def entry(self, state, choice="none", values=None, reason=None):
        e = case_entry("m:a.cs:1", "m:r.cs:10", state, "", True, 0)
        e.update({"choice": choice, "path_values": values or [], "path_open_reason": reason or ""})
        return e

    def test_counts_and_before_after(self):
        after = self.rep([self.entry("resolved", "m:r.cs:10", ["/a"]), self.entry("several", "none", ["/a", "/b"]),
                          self.entry("unresolved", "none", None, "parameter")])
        before = self.rep([self.entry("resolved", "m:r.cs:10"), self.entry("partial", "m:r.cs:20")], value_sets=False)
        write(self.base, "rules-eshop.json", after)
        write(self.base, os.path.join("reextract", "rules-eshop.json"), before)
        runs = analyze.load_runs(self.base)
        text = "\n".join(analyze.section_value_sets(runs, analyze.load_cases(self.base),
                                                     analyze.load_reextract(self.base)))
        self.assertIn("| eshop | yes | 1 | 1 | 0 | 1 | 2/3 | 1 | 1 | 0 | 0 |", text)
        self.assertIn("| eshop | 1 |", text)
        self.assertIn("| eshop | 2 | 1 |", text)
        self.assertIn("| all | 2 | 1 |", text)

    def test_ranks_use_the_stored_representative_endpoint(self):
        os.makedirs(os.path.join(self.base, "results", "logs"))
        with open(os.path.join(self.base, "results", "logs", "candidates-eshop.yaml"), "w") as f:
            f.write("cases:\n  # m:r.cs:9 GET /a A\n  - caller: m:a.cs:1\n")
        rep = self.rep([self.entry("resolved")])
        rep["deciders"][0]["cases"][0].update({"caller": "m:a.cs:1", "expect": "m:r.cs:9"})
        write(self.base, "rules-eshop.json", rep)
        ranks = analyze.compute_ranks(self.base, analyze.load_cases(self.base))
        self.assertEqual(ranks["e001"], "0")

    def test_success_section(self):
        write(self.base, "rules-eshop.json", self.rep([self.entry("resolved", "m:r.cs:10", ["/a"])]))
        write(self.base, "perf-spec011.json", {"member": "m", "runs": 1, "method": "x", "main": [[10.0, 1, 1048576]],
                                               "branch": [[10.5, 1, 2097152]], "latency_ms": {"e": [3.0, 4.0]}})
        runs = analyze.load_runs(self.base)
        text = "\n".join(analyze.section_success(runs, analyze.load_cases(self.base), {"e001": "3"}, self.base))
        self.assertIn("+5.0%", text)
        self.assertIn("worst 4.0 ms of 2 calls", text)
        self.assertIn("(2.0x)", text)

    def test_old_reports_skip(self):
        write(self.base, "rules-eshop.json", report({}))
        runs = analyze.load_runs(self.base)
        self.assertIn("No rules report carries the spec 011 keys",
                      "\n".join(analyze.section_value_sets(runs, {}, {})))


if __name__ == "__main__":
    unittest.main()
