import json
import os
import re
import unittest

import cutoff


def rep(decider, cases):
    return {"deciders": [{"name": decider, "cases": cases}]}


def case(choice, expect, score):
    return {"caller": "m:f:1", "expect": expect, "choice": choice, "score": score,
            "outcome": "x", "tags": []}


class CutoffTest(unittest.TestCase):
    def test_link_choices_skips_none_unanswered_and_unscored(self):
        r = rep("nimble", [case("a", "a", 0.9), case("none", "a", 0.9), case("", "a", None),
                           case("b", "a", None), case("b", "a", 0.5)])
        self.assertEqual(cutoff.link_choices([r, rep("other", [case("a", "a", 1)])], "nimble"),
                         [(0.9, True), (0.5, False)])

    def test_cutoff_is_lowest_score_meeting_both_bars(self):
        # 20 correct at 0.99, then 2 wrong at 0.95, then 10 wrong at 0.5.
        ch = [(0.99, True)] * 20 + [(0.95, False)] * 2 + [(0.5, False)] * 10
        # >= 0.95: 20/22 = 0.909 -> passes; >= 0.5: 20/32 fails.
        self.assertEqual(cutoff.find_cutoff(ch), 0.95)

    def test_no_cutoff_below_min_n(self):
        self.assertIsNone(cutoff.find_cutoff([(0.99, True)] * 19))

    def test_no_cutoff_below_precision(self):
        self.assertIsNone(cutoff.find_cutoff([(0.99, True)] * 17 + [(0.99, False)] * 3))

    def test_heldout_failure_gives_no_cutoff(self):
        dev = [(0.99, True)] * 20
        held = [(0.99, True)] * 5 + [(0.99, False)] * 5
        self.assertIn("fails on the held-out set", cutoff.report("n", dev, held, None))

    def test_heldout_pass_gives_cutoff(self):
        dev = [(0.99, True)] * 20
        self.assertIn("**Result:** cutoff 0.9900.", cutoff.report("n", dev, dev, None))

    def test_without_heldout_is_only_an_estimate(self):
        self.assertIn("development estimate", cutoff.report("n", [(0.99, True)] * 20, None, None))

    def test_wilson_matches_known_value(self):
        lo, hi = cutoff.wilson(18, 20)
        self.assertAlmostEqual(lo, 0.699, places=3)
        self.assertAlmostEqual(hi, 0.972, places=3)


HERE = os.path.dirname(os.path.abspath(__file__))
PRECISION_GO = os.path.join(HERE, "..", "..", "internal", "httplink", "precision.go")
CUTOFF_GO = os.path.join(HERE, "..", "..", "internal", "httplink", "cutoff.go")
WORKSPACES = ("eshop", "airflow", "sentry")


def outcomes(case_map):
    return {"deciders": [{"name": "d", "by_tag": {k: {v: 1} for k, v in case_map.items()}}]}


class PerLabelTest(unittest.TestCase):
    def test_rules_link_wins_then_model_link(self):
        rules = outcomes({"e001": "correct_link", "e002": "wrong_link", "e003": "missed", "e004": "missed",
                          "config": "correct_link"})
        model = outcomes({"e001": "wrong_link", "e002": "correct_link", "e003": "correct_link",
                          "e004": "missed", "e005": "false_link", "constants": "correct_link"})
        got = cutoff.per_label([rules], [model])
        # matched: e001 ok, e002 wrong. possible: e003 ok, e005 false link (case absent from rules).
        self.assertEqual(got, {"matched": (1, 2), "possible": (1, 2)})

    def test_label_rows_empty_label_is_dash(self):
        rows = cutoff.label_rows({"matched": (16, 19), "possible": (44, 57)})
        self.assertEqual(rows[0], "| matched | 19 | 0.84 | [0.62-0.94] |")
        self.assertEqual(rows[1], "| model_linked | 0 | - | - |")


def parse_precision_go():
    """Entries of builtinPrecision in precision.go: one struct literal per line."""
    src = open(PRECISION_GO).read()
    body = src[src.index("var builtinPrecision"):]
    body = body[:body.index("\n}\n")]
    entries = []
    for line in body.splitlines()[1:]:
        line = line.strip()
        if not line.startswith("{"):
            continue
        field = lambda name: re.search(name + r': ("([^"]*)"|[\w.]+)', line)
        get = lambda name: (m.group(2) if m.group(2) is not None else m.group(1)) if (m := field(name)) else ""
        entries.append({"decider": {"DeciderRules": "rules", "DeciderModel": "model"}[get("Decider")],
                        "model": get("Model"), "digest": get("Digest"), "label": get("Label"), "n": int(get("N")),
                        "precision": float(get("Precision")), "low": float(get("Low")), "high": float(get("High"))})
    return entries


class PrecisionTableTest(unittest.TestCase):
    """SC-006: internal/httplink/precision.go equals what cutoff.py computes from the committed runs."""

    def test_go_table_matches_committed_results(self):
        def load(prefix):
            out = []
            for w in WORKSPACES:
                with open(os.path.join(HERE, "results", f"{prefix}-{w}.json")) as f:
                    out.append(json.load(f))
            return out
        counts = cutoff.per_label(load("rules"), load("nimble-mac"))
        entries = parse_precision_go()
        self.assertTrue(entries)
        digest = re.search(r'Digest: "([0-9a-f]{64})"', open(CUTOFF_GO).read()).group(1)
        seen = set()
        for e in entries:
            k, n = counts[e["label"]]
            lo, hi = cutoff.wilson(k, n)
            self.assertEqual(
                (e["n"], f"{e['precision']:.2f}", f"{e['low']:.2f}", f"{e['high']:.2f}"),
                (n, f"{k / n:.2f}", f"{lo:.2f}", f"{hi:.2f}"), e)
            if e["decider"] == "model":
                self.assertEqual((e["model"], e["digest"]), ("nimble:9b", digest))
            else:
                self.assertEqual((e["model"], e["digest"]), ("", ""))
            seen.add(e["label"])
        # Every measured label has an entry, and model_linked (no cases) none.
        self.assertEqual(seen, {l for l, (_, n) in counts.items() if n >= 10})


if __name__ == "__main__":
    unittest.main()
