#!/usr/bin/env python3
"""Measure the model_linked score cutoff of the cross-service link step (standard library only).

The link step labels a model's choice `model_linked` only when its score reaches a cutoff measured
for that model and digest; otherwise the choice is `possible` (specs/009-cross-service-http-links,
research R7). This script computes the cutoff from `lens eval-http --json` reports whose deciders
carry per-case answers (`cases`).

Method (R7):
  1. Link choices are answers that name an endpoint (choice not "none" and not empty) with a score.
     A choice is correct when it equals the case's expected endpoint.
  2. On the development reports, for every distinct score s, precision of the link choices with
     score >= s and their count n.
  3. Cutoff = the lowest s with precision >= 0.90 and n >= 20.
  4. On the held-out reports, precision at that cutoff must also be >= 0.90; otherwise there is
     no cutoff.

Usage:
  python3 cutoff.py --decider NAME --dev a.json [b.json ...] --heldout c.json [...] [--public d.json ...]
Prints a Markdown report to stdout. The held-out and public sets are optional; without held-out
reports the cutoff is only a development estimate and the report says so.
"""
import argparse
import json
import math
import re
import sys

MIN_PRECISION = 0.90
MIN_N = 20


def wilson(k, n, z=1.96):
    """Wilson score interval for k successes in n trials."""
    if n == 0:
        return (0.0, 0.0)
    p = k / n
    d = 1 + z * z / n
    c = p + z * z / (2 * n)
    r = z * math.sqrt(p * (1 - p) / n + z * z / (4 * n * n))
    return ((c - r) / d, (c + r) / d)


def link_choices(reports, decider):
    """(score, correct) for every scored link choice of the named decider across reports."""
    out = []
    for rep in reports:
        for d in rep.get("deciders", []):
            if d.get("name") != decider:
                continue
            for c in d.get("cases") or []:
                choice, score = c.get("choice") or "", c.get("score")
                if choice in ("", "none") or score is None:
                    continue
                out.append((float(score), choice == c.get("expect")))
    return out


def at_or_above(choices, s):
    """(correct, n) of the choices with score >= s."""
    picked = [ok for sc, ok in choices if sc >= s]
    return sum(picked), len(picked)


def find_cutoff(choices, min_precision=MIN_PRECISION, min_n=MIN_N):
    """The lowest score s with precision >= min_precision over >= min_n choices, or None."""
    best = None
    for s in sorted({sc for sc, _ in choices}, reverse=True):
        k, n = at_or_above(choices, s)
        if n >= min_n and k / n >= min_precision:
            best = s
    return best


LINK_OUTCOMES = ("correct_link", "wrong_link", "false_link")
CASE_ID = re.compile(r"^[a-z]\d{3}$")


def case_outcomes(report, decider=None):
    """{case id: outcome} from a report's by_tag (one key per case id, each naming its outcome)."""
    for d in report.get("deciders", []):
        if decider is None or d.get("name") == decider:
            return {k: next(iter(v)) for k, v in (d.get("by_tag") or {}).items() if CASE_ID.match(k)}
    return {}


def per_label(rules_runs, model_runs):
    """Per-label (correct, n): a case takes the rules decider's link when it has one (matched),
    else the model's link (possible). Each argument is a list of reports, one per workspace, in the
    same workspace order; case ids are unique within a workspace."""
    counts = {"matched": [0, 0], "possible": [0, 0]}
    for rules, model in zip(rules_runs, model_runs):
        r, m = case_outcomes(rules), case_outcomes(model)
        for case in sorted(set(r) | set(m)):
            label, outcome = None, None
            if r.get(case) in LINK_OUTCOMES:
                label, outcome = "matched", r[case]
            elif m.get(case) in LINK_OUTCOMES:
                label, outcome = "possible", m[case]
            if label:
                counts[label][1] += 1
                counts[label][0] += outcome == "correct_link"
    return {k: tuple(v) for k, v in counts.items()}


def label_rows(counts):
    """Markdown rows of the per-label table, interval to two places."""
    rows = []
    for label in ("matched", "model_linked", "possible"):
        k, n = counts.get(label, (0, 0))
        if n == 0:
            rows.append(f"| {label} | 0 | - | - |")
        else:
            lo, hi = wilson(k, n)
            rows.append(f"| {label} | {n} | {k / n:.2f} | [{lo:.2f}-{hi:.2f}] |")
    return rows


def fmt_row(label, choices, s):
    k, n = at_or_above(choices, s)
    if n == 0:
        return f"| {label} | 0 | - | - |"
    lo, hi = wilson(k, n)
    return f"| {label} | {n} | {k / n:.2f} | [{lo:.2f}-{hi:.2f}] |"


def curve(choices, points=(0.5, 0.7, 0.9, 0.95, 0.99, 0.995, 0.999)):
    rows = ["| score >= | n | precision | 95% |", "|---|---|---|---|"]
    for p in points:
        k, n = at_or_above(choices, p)
        if n == 0:
            rows.append(f"| {p} | 0 | - | - |")
            continue
        lo, hi = wilson(k, n)
        rows.append(f"| {p} | {n} | {k / n:.2f} | [{lo:.2f}-{hi:.2f}] |")
    return rows


def report(decider, dev, heldout, public):
    out = [f"# model_linked cutoff for `{decider}`", ""]
    out += [f"Rule: lowest score with precision >= {MIN_PRECISION:.2f} over >= {MIN_N} link choices "
            "on the development set, confirmed on the held-out set (research R7).", ""]
    cut = find_cutoff(dev)
    if cut is None:
        verdict = "no cutoff: no score reaches the precision bar on the development set"
    elif heldout is None:
        verdict = f"development estimate {cut:.4f} (no held-out set given; not a measured cutoff)"
    else:
        k, n = at_or_above(heldout, cut)
        if n and k / n >= MIN_PRECISION:
            verdict = f"cutoff {cut:.4f}"
        else:
            verdict = f"no cutoff: the development cutoff {cut:.4f} fails on the held-out set"
    out += [f"**Result:** {verdict}.", ""]
    sets = [("development", dev), ("held-out", heldout), ("public", public)]
    if cut is not None:
        out += ["At the development cutoff:", "", "| set | n | precision | 95% |", "|---|---|---|---|"]
        out += [fmt_row(name, ch, cut) for name, ch in sets if ch is not None]
        out.append("")
    for name, ch in sets:
        if ch is None:
            continue
        out += [f"## {name} ({len(ch)} scored link choices)", ""] + curve(ch) + [""]
    return "\n".join(out)


def main(argv):
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--decider", required=True)
    ap.add_argument("--dev", nargs="+", required=True)
    ap.add_argument("--heldout", nargs="+")
    ap.add_argument("--public", nargs="+")
    a = ap.parse_args(argv)

    def load(paths):
        if not paths:
            return None
        reps = []
        for p in paths:
            with open(p) as f:
                reps.append(json.load(f))
        return link_choices(reps, a.decider)

    print(report(a.decider, load(a.dev), load(a.heldout), load(a.public)))


if __name__ == "__main__":
    main(sys.argv[1:])
