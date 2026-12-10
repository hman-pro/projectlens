#!/usr/bin/env python3
"""Analysis of the eval-http OSS benchmark runs (standard library only, deterministic).

Inputs: cases/<workspace>.yaml, results/<run>[-oracle]-<workspace>.json (one `lens eval-http --json`
report each), results/ranks.tsv and results/projectlens-commit.txt (both optional).

Usage:
  python3 analyze.py ranks   write results/ranks.tsv from results/logs/candidates-<workspace>.yaml
  python3 analyze.py         write RESULTS.md (the only thing printed is its path)

Every case carries a unique id tag (eNNN, aNNN, sNNN). A report's by_tag table holds one outcome
under that tag, which gives the per-case outcome without parsing anything else.

RESULTS.md sections, in order:
  1. Header          ProjectLens commit; cases, stale cases and shortlist recall per workspace.
  2. Scores          per run (and "<run> (oracle)"), all workspaces and each workspace: outcome
                     counts, precision = CL/(CL+WL+FL) and recall = CL/scored link cases, each
                     with a Wilson 95% interval.
  3. Retrieval vs decision   recall with real retrieval vs with the answer placed in the shortlist
                     (oracle), and how many answers the oracle had to place.
  4. Shortlist split correct links when the expected endpoint sits at shortlist rank 0-14, 15-19
                     or is absent (needs ranks.tsv).
  5. By tag          correct (correct_link or correct_none) over cases per tag, normal runs.
  6. Without dev-tool   the all-workspaces row again with dev-tool cases removed.
  7. Paired          exact two-sided sign test on cases where exactly one of two runs is correct.
  8. Latency, calibration, errors   p50/p95 per workspace, calibration buckets, decision errors.
  9. Spec 010: honest callers   (rules run only, needs the path/coverage keys of the reports)
       Coverage      labelled link cases whose endpoint is in the callers answer: the call's link, its
                     candidate list, or cannot be ruled out (SC-001); unscored link cases listed apart.
       Cannot be ruled out   median and p90 size of that part per labelled endpoint (SC-002),
                     with a host map when results/hostmap/rules-<workspace>.json exists.
       Depth recall  link cases whose endpoint ranks within the first k of every endpoint (needs
                     results/depth.tsv, written by `python3 analyze.py ranks` from the depth candidates).
       Miss causes by path state   link cases per path state and source: linked by rules, shortlisted,
                     covered, and not covered.
"""
import collections
import glob
import json
import math
import os
import re
import sys
from math import comb

WORKSPACES = ["eshop", "airflow", "sentry"]
RUN_ORDER = ["rules", "qwen3c30", "nimble", "nimble-mac"]
GOOD = ("correct_link", "correct_none")
TAGS = ["same-member", "cross-member", "external", "cross-language", "not-http", "test-client", "config",
        "constants", "wrapper", "prefix", "lookalike", "param", "multi-target", "dev-tool", "uncaught-caller"]
ID_TAG = re.compile(r"[eas]\d{3}")
HERE = os.path.dirname(os.path.abspath(__file__))


# ---- statistics -------------------------------------------------------------------------------

def wilson(k, n, z=1.96):
    """Wilson score interval for k successes in n trials."""
    if n == 0:
        return (0.0, 0.0)
    p = k / n
    d = 1 + z * z / n
    c = p + z * z / (2 * n)
    r = z * math.sqrt(p * (1 - p) / n + z * z / (4 * n * n))
    return ((c - r) / d, (c + r) / d)


def sign_p(a, b):
    """Exact two-sided sign test p-value for a and b discordant cases."""
    n = a + b
    if n == 0:
        return 1.0
    return min(1.0, 2 * sum(comb(n, i) for i in range(min(a, b) + 1)) / 2 ** n)


def fmt_p(p):
    return f"{p:.4f}"


# ---- loading ----------------------------------------------------------------------------------

def load_cases(base):
    """Return {id: {workspace, caller, expect, kind, tags}} from cases/*.yaml."""
    cases = {}
    for path in sorted(glob.glob(os.path.join(base, "cases", "*.yaml"))):
        ws, cur = None, None
        with open(path) as f:
            for line in f:
                m = re.match(r"workspace:\s*(\S+)", line)
                if m:
                    ws = m.group(1)
                m = re.match(r"\s*- caller:\s*(\S+)", line)
                if m:
                    cur = {"workspace": ws, "caller": m.group(1), "expect": "", "kind": "link", "tags": []}
                m = re.match(r"\s+expect:\s*(\S+)", line)
                if m and cur:
                    cur["expect"] = m.group(1)
                    cur["kind"] = "none" if m.group(1) == "none" else "link"
                m = re.match(r"\s+tags:\s*\[(.*)\]", line)
                if m and cur:
                    cur["tags"] = [t.strip() for t in m.group(1).split(",")]
                    ids = [t for t in cur["tags"] if ID_TAG.fullmatch(t)]
                    if len(ids) != 1:
                        sys.exit(f"{path}: case {cur['caller']} needs exactly one id tag, has {ids}")
                    if ids[0] in cases:
                        sys.exit(f"{path}: duplicate case id {ids[0]}")
                    cases[ids[0]] = cur
    return cases


def case_outcomes(report):
    """{case id: outcome} from the first decider's by_tag table."""
    out = {}
    for tag, counts in report["deciders"][0]["by_tag"].items():
        seen = [o for o, n in counts.items() if n]
        if ID_TAG.fullmatch(tag) and seen:
            if len(seen) != 1 or counts[seen[0]] != 1:
                sys.exit(f"report {report.get('workspace')}: case {tag} has several outcomes: {counts}")
            out[tag] = seen[0]
    return out


def split_name(filename):
    """results/<run>[-oracle]-<ws>.json -> (run, oracle, workspace) or None."""
    stem = filename[:-len(".json")]
    for ws in WORKSPACES:
        if stem.endswith("-" + ws):
            run = stem[:-len(ws) - 1]
            oracle = run.endswith("-oracle")
            return (run[:-len("-oracle")] if oracle else run), oracle, ws
    return None


def load_runs(base):
    """{(run, oracle): {workspace: report}} for every results/*.json."""
    runs = collections.defaultdict(dict)
    for path in sorted(glob.glob(os.path.join(base, "results", "*.json"))):
        parts = split_name(os.path.basename(path))
        if parts:
            with open(path) as f:
                runs[(parts[0], parts[1])][parts[2]] = json.load(f)
    return runs


def run_names(runs):
    names = {r for r, oracle in runs if not oracle}
    known = [r for r in RUN_ORDER if r in names]
    return known + sorted(names - set(known))


def usable(rep):
    """A report counts only if its decider was available (an unreachable model exits 0 with none)."""
    return bool(rep["deciders"]) and rep["deciders"][0].get("available", True)


def merged_outcomes(by_ws):
    per = {}
    for rep in by_ws.values():
        if usable(rep):
            per.update(case_outcomes(rep))
    return per


def problems(by_ws, cases):
    """Reasons a run does not cover every workspace; such runs stay out of all-workspaces rows."""
    out = []
    for ws in sorted({c["workspace"] for c in cases.values()}):
        if ws not in by_ws:
            out.append(f"{ws}: no report")
        elif not usable(by_ws[ws]):
            out.append(f"{ws}: decider unavailable")
    return out


def complete_runs(runs, cases):
    return {k: v for k, v in runs.items() if not problems(v, cases)}


# ---- shortlist ranks --------------------------------------------------------------------------

def parse_candidates(path):
    """{caller: [endpoint ids in shortlist order]} from a candidates file."""
    out, block = {}, []
    with open(path) as f:
        for line in f:
            if re.match(r"\s*# call:", line):
                block = []
                continue
            m = re.match(r"\s*# (\S+:\S+:\d+)\s", line)
            if m:
                block.append(m.group(1))
                continue
            m = re.match(r"\s*- caller:\s*(\S+)", line)
            if m:
                out[m.group(1)] = block
                block = []
    return out


def compute_ranks(base, cases, prefix="candidates"):
    """{case id: rank} where rank is a 0-based position, '-' when absent, 'n/a' for none cases.

    prefix names the candidates files: "candidates" (the shortlist) or "depth" (every endpoint)."""
    shortlists = {}
    for ws in WORKSPACES:
        path = os.path.join(base, "results", "logs", f"{prefix}-{ws}.yaml")
        if os.path.exists(path):
            shortlists[ws] = parse_candidates(path)
    ranks = {}
    for cid, c in cases.items():
        if c["workspace"] not in shortlists:
            continue
        if c["kind"] == "none":
            ranks[cid] = "n/a"
            continue
        sl = shortlists.get(c["workspace"], {}).get(c["caller"], [])
        ranks[cid] = str(sl.index(c["expect"])) if c["expect"] in sl else "-"
    return ranks


def write_ranks(base):
    """Write results/ranks.tsv (shortlist ranks) and, when depth candidates exist, results/depth.tsv."""
    cases = load_cases(base)
    path = None
    for prefix, name in (("candidates", "ranks.tsv"), ("depth", "depth.tsv")):
        ranks = compute_ranks(base, cases, prefix)
        if prefix == "depth" and not ranks:
            continue
        for ws in sorted({c["workspace"] for c in cases.values()}):
            if not any(cases[t]["workspace"] == ws for t in ranks):
                print(f"warning: no {prefix} file for {ws}; its cases are left out of {name}", file=sys.stderr)
        out = os.path.join(base, "results", name)
        with open(out, "w") as f:
            for cid in sorted(ranks):
                f.write(f"{cid}\t{cases[cid]['workspace']}\t{ranks[cid]}\n")
        path = path or out
    return path


def read_ranks(base, name="ranks.tsv"):
    path = os.path.join(base, "results", name)
    if not os.path.exists(path):
        return None
    with open(path) as f:
        return {p[0]: p[2] for p in (l.rstrip("\n").split("\t") for l in f) if len(p) == 3}


# ---- rows -------------------------------------------------------------------------------------

def row_stats(per, cases, scope=None, skip_tag=None):
    """Outcome counts, precision and recall (with Wilson intervals) over the scored cases."""
    ids = [t for t in per if t in cases
           and (scope is None or cases[t]["workspace"] == scope)
           and (skip_tag is None or skip_tag not in cases[t]["tags"])]
    c = collections.Counter(per[t] for t in ids)
    cl, wl, fl = c["correct_link"], c["wrong_link"], c["false_link"]
    made = cl + wl + fl
    links = sum(1 for t in ids if cases[t]["kind"] == "link")
    return {"n": len(ids), "CL": cl, "WL": wl, "FL": fl, "MS": c["missed"], "CN": c["correct_none"],
            "ER": c["error"],
            "precision": (cl / made if made else 0.0,) + wilson(cl, made),
            "recall": (cl / links if links else 0.0,) + wilson(cl, links),
            "made": made, "links": links}


def fmt_interval(triple, denom):
    if not denom:
        return "-"
    return f"{triple[0]:.2f} [{triple[1]:.2f}-{triple[2]:.2f}]"


def score_row(label, r):
    return (f"| {label} | {r['n']} | {r['CL']} | {r['WL']} | {r['FL']} | {r['MS']} | {r['CN']} | {r['ER']} | "
            f"{fmt_interval(r['precision'], r['made'])} | {fmt_interval(r['recall'], r['links'])} |")


SCORE_HEAD = ["| run | n | CL | WL | FL | MS | CN | ER | precision [95%] | recall [95%] |",
              "|---|---|---|---|---|---|---|---|---|---|"]


def labelled_runs(runs):
    """[(label, run, oracle, per-case outcomes)] in display order."""
    out = []
    for r in run_names(runs):
        for oracle in (False, True):
            if (r, oracle) in runs:
                out.append((f"{r} (oracle)" if oracle else r, r, oracle, merged_outcomes(runs[(r, oracle)])))
    return out


# ---- sections ---------------------------------------------------------------------------------

def section_header(base, runs, cases):
    commit_path = os.path.join(base, "results", "projectlens-commit.txt")
    commits = []
    if os.path.exists(commit_path):
        with open(commit_path) as f:
            commits = [l.strip() for l in f if l.strip()]
    lines = ["# eval-http OSS benchmark results", ""]
    if len(commits) > 1:
        lines += ["**MIXED COMMITS: the runs were made with different ProjectLens code; do not publish.**", ""]
    lines += [f"ProjectLens commit: `{', '.join(commits) or 'unknown'}`", "",
             "| workspace | cases | stale | shortlist recall |", "|---|---|---|---|"]
    for ws in WORKSPACES:
        reps = [runs[k][ws] for k in sorted(runs) if ws in runs[k]]
        if reps:
            t = reps[0]["totals"]
            lines.append(f"| {ws} | {t['cases']} | {t['stale']} | {t['shortlist_recall']:.2f} |")
        else:
            n = sum(1 for c in cases.values() if c["workspace"] == ws)
            lines.append(f"| {ws} | {n} (no report) | - | - |")
    return lines


def section_stale_note(runs):
    """One line when runs of one workspace disagree on the stale count (made with different extractor code)."""
    diff = []
    for ws in WORKSPACES:
        stale = {r: rep[ws]["totals"]["stale"] for (r, _), rep in runs.items() if ws in rep}
        if len(set(stale.values())) > 1:
            diff.append(ws + " (" + ", ".join(f"{r} {n}" for r, n in sorted(stale.items())) + ")")
    if not diff:
        return []
    return ["", "Note: stale counts differ between runs of " + "; ".join(diff) + ". The rules runs were regenerated "
            "with current extraction, which no longer extracts a commented-out call (eshop e006, an `expect: none` "
            "case), so it is stale there and still scored in the earlier model runs; no link changed."]


def section_scores(runs, cases):
    complete = complete_runs(runs, cases)
    lines = ["", "## Scores", "",
             "The all-workspaces rows and every comparison below include only runs with an available "
             "report for every workspace (see Run problems); per-workspace rows use whatever is available."]
    for scope in [None] + WORKSPACES:
        lines += ["", f"### {scope or 'All workspaces'}", ""] + SCORE_HEAD
        for label, _, _, per in labelled_runs(complete if scope is None else runs):
            lines.append(score_row(label, row_stats(per, cases, scope)))
    return lines


def section_retrieval(runs, cases):
    runs = complete_runs(runs, cases)
    lines = ["", "## Retrieval vs decision", "",
             "Oracle placed = link cases whose expected endpoint was absent from the shortlist or ranked 15-19.", "",
             "| decider | recall (normal) | recall (oracle) | oracle placed |", "|---|---|---|---|"]
    for r in run_names(runs):
        if (r, True) not in runs:
            continue
        n = row_stats(merged_outcomes(runs[(r, False)]), cases)
        o = row_stats(merged_outcomes(runs[(r, True)]), cases)
        placed = sum(rep["totals"].get("oracle_placed", 0) for rep in runs[(r, True)].values())
        lines.append(f"| {r} | {fmt_interval(n['recall'], n['links'])} | "
                     f"{fmt_interval(o['recall'], o['links'])} | {placed} |")
    return lines


def rank_bucket(rank):
    if rank in ("-", "n/a"):
        return "absent" if rank == "-" else None
    return "0-14" if int(rank) < 15 else "15-19"


def section_shortlist(runs, cases, ranks):
    runs = complete_runs(runs, cases)
    lines = ["", "## Shortlist split"]
    if ranks is None:
        return lines + ["", "results/ranks.tsv is missing (run `python3 analyze.py ranks`); section skipped."]
    buckets = ["0-14", "15-19", "absent"]
    missing = sorted({c["workspace"] for t, c in cases.items() if t not in ranks})
    lines += ["", "Correct links by the expected endpoint's rank in the shortlist, over the link cases each run scored."]
    if missing:
        lines += ["", f"Workspaces without ranks (left out): {', '.join(missing)}."]
    lines += ["", "| run | rank 0-14 | rank 15-19 | absent |", "|---|---|---|---|"]
    for label, _, oracle, per in labelled_runs(runs):
        if oracle:
            continue
        links = [t for t, c in cases.items() if c["kind"] == "link" and t in ranks and t in per]
        cells = []
        for b in buckets:
            in_b = [t for t in links if rank_bucket(ranks[t]) == b]
            cells.append(f"{sum(per[t] == 'correct_link' for t in in_b)}/{len(in_b)}")
        lines.append(f"| {label} | " + " | ".join(cells) + " |")
    return lines


def section_tags(runs, cases):
    runs = complete_runs(runs, cases)
    normal = [(l, per) for l, _, o, per in labelled_runs(runs) if not o]
    lines = ["", "## By tag", "", "Correct (correct_link or correct_none) over cases, normal runs.", "",
             "| tag (cases) | " + " | ".join(l for l, _ in normal) + " |",
             "|---|" + "---|" * len(normal)]
    for tag in TAGS:
        ids = [t for t, c in cases.items() if tag in c["tags"] and any(t in per for _, per in normal)]
        if ids:
            cells = [str(sum(per.get(t) in GOOD for t in ids)) for _, per in normal]
            lines.append(f"| {tag} ({len(ids)}) | " + " | ".join(cells) + " |")
    return lines


def section_devtool(runs, cases):
    runs = complete_runs(runs, cases)
    lines = ["", "## Without dev-tool", "", "All workspaces, cases tagged dev-tool removed.", ""] + SCORE_HEAD
    for label, _, _, per in labelled_runs(runs):
        lines.append(score_row(label, row_stats(per, cases, skip_tag="dev-tool")))
    return lines


def paired_line(a_name, a, b_name, b):
    ids = [t for t in a if t in b]
    only_a = sum(a[t] in GOOD and b[t] not in GOOD for t in ids)
    only_b = sum(b[t] in GOOD and a[t] not in GOOD for t in ids)
    same = sum(a[t] == b[t] for t in ids)
    return f"| {a_name} vs {b_name} | {only_a} | {only_b} | {fmt_p(sign_p(only_a, only_b))} | {same}/{len(ids)} |"


def section_paired(runs, cases):
    runs = complete_runs(runs, cases)
    head = ["| pair | only first | only second | p (sign test) | same outcome |", "|---|---|---|---|---|"]
    names = run_names(runs)
    lines = ["", "## Paired", "", "Exact two-sided sign test on cases where exactly one of the two is correct.",
             "", "### Between deciders (normal)", ""] + head
    for i, a in enumerate(names):
        for b in names[i + 1:]:
            lines.append(paired_line(a, merged_outcomes(runs[(a, False)]), b, merged_outcomes(runs[(b, False)])))
    lines += ["", "### Normal vs oracle", ""] + head
    for r in names:
        if (r, True) in runs:
            lines.append(paired_line(r, merged_outcomes(runs[(r, False)]),
                                     f"{r} (oracle)", merged_outcomes(runs[(r, True)])))
    return lines


def section_latency(runs, cases):
    lines = ["", "## Latency, calibration, errors", "", "### Latency p50/p95 (ms)", "",
             "| run | " + " | ".join(WORKSPACES) + " |", "|---|" + "---|" * len(WORKSPACES)]
    cal_lines = ["", "### Calibration (correct/n by confidence bucket, all workspaces)", "",
                 "Buckets are disjoint: [0.5,0.7), [0.7,0.9), [0.9,1.0]. The `<0.5` column is only a count of "
                 "decisions below 0.5 (the report keeps no correct count for them).", "",
                 "| run | <0.5 (n) | 0.5-0.7 | 0.7-0.9 | 0.9-1.0 |", "|---|---|---|---|---|"]
    err_lines = ["", "### Decision errors", "", "| run | errors |", "|---|---|"]
    for r in run_names(runs):
        for oracle in (False, True):
            if (r, oracle) not in runs:
                continue
            label, by_ws = (f"{r} (oracle)" if oracle else r), runs[(r, oracle)]
            cells = []
            for ws in WORKSPACES:
                d = by_ws[ws]["deciders"][0] if ws in by_ws else None
                if d and not usable(by_ws[ws]):
                    cells.append("unavailable")
                else:
                    cells.append(f"{d['latency_p50_ms']}/{d['latency_p95_ms']}" if d else "-")
            lines.append(f"| {label} | " + " | ".join(cells) + " |")
            cal = collections.Counter()
            errors = 0
            below = 0
            for rep in by_ws.values():
                d = rep["deciders"][0]
                below += d.get("calibration_below") or 0
                errors += (d.get("counts") or {}).get("error", 0)
                for b in d.get("calibration") or []:
                    cal[(b["lo"], "n")] += b["n"]
                    cal[(b["lo"], "ok")] += b["correct"]
            cal_lines.append(f"| {label} | {below} | " + " | ".join(
                f"{cal[(lo, 'ok')]}/{cal[(lo, 'n')]}" if cal[(lo, 'n')] else "-" for lo in (0.5, 0.7, 0.9)) + " |")
            err_lines.append(f"| {label} | {errors} |")
    prob = ["", "### Run problems", ""]
    found = [(f"{r} (oracle)" if o else r, p) for (r, o), v in sorted(runs.items()) for p in problems(v, cases)]
    prob += [f"- {label}: {p}" for label, p in found] or ["None: every run has an available report for every workspace."]
    return lines + cal_lines + err_lines + prob


# ---- spec 010: honest callers -------------------------------------------------------------------

DEPTHS = [1, 5, 10, 20, 50, 100]


def percentile(xs, p):
    """Nearest-rank percentile (the one eval-http reports); 0 for no samples."""
    if not xs:
        return 0
    s = sorted(xs)
    return s[max(math.ceil(p * len(s)) - 1, 0)]


def live_link_cases(rep, cases):
    """{case id: per-case entry} of a report's scored link cases that carry the spec 010 keys."""
    by_caller = {c["caller"]: tid for tid, c in cases.items() if c["workspace"] == rep["workspace"]}
    out = {}
    for e in rep["deciders"][0].get("cases") or []:
        tid = by_caller.get(e["caller"])
        if tid and cases[tid]["kind"] == "link" and "covered" in e:
            out[tid] = e
    return out


def spec010_runs(runs, cases, name="rules"):
    """{workspace: live link cases} for the usable reports of one run that carry coverage keys."""
    by_ws = runs.get((name, False), {})
    return {ws: live_link_cases(rep, cases) for ws, rep in sorted(by_ws.items(), key=lambda kv: WORKSPACES.index(kv[0]))
            if usable(rep)}


def load_mapped(base):
    """{workspace: report} of rules runs made with a declared host map: results/hostmap/rules-<ws>.json."""
    out = {}
    for ws in WORKSPACES:
        path = os.path.join(base, "results", "hostmap", f"rules-{ws}.json")
        if os.path.exists(path):
            with open(path) as f:
                out[ws] = json.load(f)
    return out


def section_coverage(runs, cases):
    lines = ["", "### Coverage of the callers answer (spec 010 SC-001)", "",
             "A labelled link case is covered when its endpoint is the call's link target, is on the call's "
             "candidate list, or the call cannot be ruled out for it. Measured over scored link cases (the "
             "endpoint was extracted). Cases the rules decider matched to a wrong endpoint on a fully resolved "
             "path are excluded and counted apart (the answer shows that wrong link, FR-003); link cases not "
             "scored (the endpoint or caller was not extracted) are listed apart and are not counted as misses. "
             "The rules decider is the only decider; coverage does not depend on a model.", ""]
    per = spec010_runs(runs, cases)
    if not any(per.values()):
        return lines + ["No rules report carries coverage keys; regenerate with `./run.sh rules`."]
    lines += ["| workspace | scored link cases | wrongly matched, resolved (excluded) | measured | covered | not covered "
              "| unscored link cases |", "|---|---|---|---|---|---|---|"]
    tot = collections.Counter()
    miss, wrong = [], []
    for ws, d in per.items():
        scored = {cases[t]["caller"] for t in d}
        unscored = sorted(t for t, c in cases.items() if c["workspace"] == ws and c["kind"] == "link"
                          and c["caller"] not in scored)
        ex = sorted(t for t, e in d.items() if e.get("wrong_rule_match_resolved"))
        measured = {t: e for t, e in d.items() if t not in ex}
        cov = sum(1 for e in measured.values() if e["covered"])
        tot.update(scored=len(d), excluded=len(ex), measured=len(measured), covered=cov)
        wrong += ex
        miss += sorted(t for t, e in measured.items() if not e["covered"])
        lines.append(f"| {ws} | {len(d)} | {len(ex)} | {len(measured)} | {cov} | {len(measured) - cov} | {len(unscored)}"
                     + (f" ({', '.join(unscored)})" if unscored else "") + " |")
    lines.append(f"| all | {tot['scored']} | {tot['excluded']} | {tot['measured']} | {tot['covered']} | "
                 f"{tot['measured'] - tot['covered']} | |")
    pct = 100.0 * tot["covered"] / tot["measured"] if tot["measured"] else 0.0
    lines += ["", f"Covered: {tot['covered']} of {tot['measured']} measured link cases ({pct:.0f}%). "
              "Not covered: " + (", ".join(sorted(miss)) if miss else "none") + ". "
              "Excluded (wrongly matched on a resolved path): " + (", ".join(sorted(wrong)) if wrong else "none") + "."]
    return lines


def section_not_ruled_out(runs, cases, mapped_reports=None):
    lines = ["", "### Cannot be ruled out, size per labelled endpoint (spec 010 SC-002)", "",
             "For each labelled link case's endpoint, how many calls of the workspace cannot be ruled out as its "
             "callers (every call counted with the answer's own rule; rules is the only decider). Median and p90 "
             "over the scored link cases (nearest rank).", ""]
    per = spec010_runs(runs, cases)
    if not any(per.values()):
        return lines + ["No rules report carries coverage keys; regenerate with `./run.sh rules`."]
    mapped = spec010_runs({("rules", False): mapped_reports or {}}, cases)
    head = "| workspace | link cases | median | p90 |"
    lines += [head + (" median with host map | p90 with host map |" if mapped else ""),
              "|---|---|---|---|" + ("---|---|" if mapped else "")]
    allv = []
    for ws, d in per.items():
        v = [e["not_ruled_out"] for e in d.values()]
        allv += v
        row = f"| {ws} | {len(v)} | {percentile(v, 0.5)} | {percentile(v, 0.9)} |"
        if mapped:
            m = [e["not_ruled_out"] for e in mapped.get(ws, {}).values()]
            row += f" {percentile(m, 0.5)} | {percentile(m, 0.9)} |" if m else " - | - |"
        lines.append(row)
    lines.append(f"| all | {len(allv)} | {percentile(allv, 0.5)} | {percentile(allv, 0.9)} |"
                 + (" | |" if mapped else ""))
    return lines


def section_depth(runs, cases, depth):
    lines = ["", "### Recall by shortlist depth", ""]
    if depth is None:
        return lines + ["results/depth.tsv is missing (run `./run.sh candidates`); section skipped."]
    per = spec010_runs(runs, cases)
    lines += ["Link cases scored by the rules run whose endpoint ranks within the first k of every endpoint "
              "(the shortlist ranks callers by shared literal segments; the answer's shortlist is k = 20). "
              "\"absent\" counts cases whose endpoint is not among the candidates at all.", "",
              "| workspace | link cases | " + " | ".join(f"k={k}" for k in DEPTHS) + " | any rank | absent |",
              "|---|---|" + "---|" * (len(DEPTHS) + 2)]
    rows = [(ws, d) for ws, d in per.items()] + [("all", {t: e for _, d in per.items() for t, e in d.items()})]
    for ws, d in rows:
        ids = [t for t in d if t in depth]
        ranks = [int(depth[t]) for t in ids if depth[t] not in ("-", "n/a")]
        cells = [f"{sum(r < k for r in ranks)}" for k in DEPTHS]
        lines.append(f"| {ws} | {len(ids)} | " + " | ".join(cells) + f" | {len(ranks)} | {len(ids) - len(ranks)} |")
    return lines


def state_key(e):
    return e["path_state"] + (f" / {e['path_source']}" if e.get("path_source") else "")


def section_path_states(runs, cases, ranks):
    lines = ["", "### Miss causes by path state", "",
             "Scored link cases by the call's path state (and source, for a path not resolved), over all "
             "workspaces: how many rules linked correctly, how many have the endpoint within the shortlist "
             "(rank 0-19), how many are covered by the callers answer, and how many are not.", ""]
    per = spec010_runs(runs, cases)
    if not any(per.values()):
        return lines + ["No rules report carries coverage keys; regenerate with `./run.sh rules`."]
    outcomes = merged_outcomes(runs.get(("rules", False), {}))
    groups = collections.defaultdict(list)
    for d in per.values():
        for t, e in d.items():
            groups[state_key(e)].append(t)
    for k in groups:
        groups[k].sort()
    lines += ["| path state / source | link cases | linked by rules | in shortlist | covered | not covered |",
              "|---|---|---|---|---|---|"]
    for key in sorted(groups):
        ids = groups[key]
        by = {t: e for d in per.values() for t, e in d.items()}
        linked = sum(outcomes.get(t) == "correct_link" for t in ids)
        short = sum(1 for t in ids if ranks and ranks.get(t, "-") not in ("-", "n/a") and int(ranks[t]) < 20)
        cov = sum(by[t]["covered"] for t in ids)
        lines.append(f"| {key} | {len(ids)} | {linked} | {short if ranks else '-'} | {cov} | {len(ids) - cov} |")
    return lines


def write_results(base):
    cases = load_cases(base)
    runs = load_runs(base)
    lines = section_header(base, runs, cases)
    lines += section_stale_note(runs)
    lines += section_scores(runs, cases)
    lines += section_retrieval(runs, cases)
    lines += section_shortlist(runs, cases, read_ranks(base))
    lines += section_tags(runs, cases)
    lines += section_devtool(runs, cases)
    lines += section_paired(runs, cases)
    lines += section_latency(runs, cases)
    lines += ["", "## Spec 010: honest callers"]
    lines += section_coverage(runs, cases)
    lines += section_not_ruled_out(runs, cases, load_mapped(base))
    lines += section_depth(runs, cases, read_ranks(base, "depth.tsv"))
    lines += section_path_states(runs, cases, read_ranks(base))
    path = os.path.join(base, "RESULTS.md")
    with open(path, "w") as f:
        f.write("\n".join(lines) + "\n")
    return path


def main(argv, base=HERE):
    if len(argv) > 1 and argv[1] == "ranks":
        print(write_ranks(base))
    elif len(argv) == 1:
        print(write_results(base))
    else:
        sys.exit("usage: analyze.py [ranks]")


if __name__ == "__main__":
    main(sys.argv)
