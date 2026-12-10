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


if __name__ == "__main__":
    unittest.main()
