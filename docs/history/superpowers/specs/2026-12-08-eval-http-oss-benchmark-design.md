# Design: public `eval-http` benchmark package

**Status**: draft for review · **Date**: 2026-12-08 · **Depends on**: specs 006, 007, 008 (all merged)

## Goal

A reader clones ProjectLens, runs one fetch script and one run script, and gets the same numbers the
benchmark publishes: how well each decider links an HTTP client call to the server endpoint it reaches,
on three public open-source codebases, with retrieval measured apart from the decision (`--oracle`).

## What ships in `bench/eval-http-oss/`

| File | What |
|---|---|
| `README.md` | What it measures, how to reproduce (prerequisites, 4 commands), headline table, limits, licences |
| `repos.lock` | One line per member: workspace, member slug, Git URL, pinned commit |
| `fetch.sh` | Clones each member at its pinned commit into `$BENCH_SRC` (default `./src`, git-ignored); renders `workspaces.yaml` from the template |
| `workspaces.template.yaml` | Registry with `${BENCH_SRC}` placeholders and `${PROJECTLENS_DATABASE_URL}` |
| `index.yaml` | Code-stage-only index config (no embeddings, summaries or datastore) |
| `cases/{eshop,airflow,sentry}.yaml` | 160 labelled cases (eShop 46, Airflow 83, Sentry + Snuba + Launchpad 31), each with a unique id tag and a one-line `# why` |
| `LABELS.md` | How the labels were made (two blind labelers, 100% agreement on kept cases, maintainer review of judgment calls and a random 20%), the seven judgment calls with the ruling taken, the three dropped cases |
| `labeling-brief.md` | The brief the labelers worked from, with machine paths replaced by placeholders |
| `run.sh` | The run matrix (below); model endpoints from environment variables, nothing host-specific |
| `analyze.py` | Standard library only; reads `results/*.json` and the cases; writes `RESULTS.md` (per-workspace and overall precision/recall with Wilson intervals, shortlist split, by-tag table, paired sign tests, latency) |
| `results/*.json` + `RESULTS.md` | The published run's reports, committed, so the numbers can be read and re-analysed without a GPU |

Workspaces: eShop (C#), Apache Airflow (Python), Sentry with Snuba and Launchpad (Python). Links never
cross languages.

## Run matrix (re-run on main for the published numbers)

| Run | Decider | Host | Modes |
|---|---|---|---|
| `rules` | rules | any | normal, `--oracle` |
| `qwen3c30` | `qwen3-coder:30b`, `num_ctx` 32768 | 24 GB GPU | normal, `--oracle` |
| `nimble` | `nimble:9b` | 24 GB GPU | normal, `--oracle` |
| `nimble-mac` | `nimble:9b` | Apple-silicon laptop | normal, `--oracle` |

Input fitting (spec 007) is always on and replaces the old local "budget" variant. About 2 hours of GPU
time; the Mac runs in parallel.

## Decisions (recommended; change any before "go")

1. **Commit the results.** Readers see the numbers without a GPU and can re-analyse them; a re-run
   overwrites them. Cost: ~150 KB of JSON in the repo.
2. **Labels as adjudicated.** J1–J7 keep the labelers' choice (the maintainer reviewed the sheet and
   changed nothing). J4's dev-only Snuba routes stay links tagged `dev-tool`, so `analyze.py` can also
   report without them.
3. **No CI job.** The runs need local models; CI cannot run them. `analyze.py` is deterministic over the
   committed results; a reader can check it reproduces `RESULTS.md`.
4. **No source code redistributed.** Cases hold repository-relative paths, line numbers and one-line
   evidence notes; code is fetched at pinned commits under each project's own licence (eShop MIT, Airflow
   Apache-2.0, Sentry/Snuba/Launchpad FSL), stated in the README.
5. **Generic and private-safe.** No personal paths, host names or employer names; endpoints come from
   `QWEN_ENDPOINT` / `AUTOTRUST_ENDPOINT` (default the local Ollama).

## Out of scope

The Medium article (written from `RESULTS.md` afterwards); new cases or workspaces; extractor
improvements found while labelling (logged in `docs/tasks.md`).
