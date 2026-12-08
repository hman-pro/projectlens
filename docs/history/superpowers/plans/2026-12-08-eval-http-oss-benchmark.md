# Plan: public `eval-http` benchmark package

Design: [2026-12-08-eval-http-oss-benchmark-design.md](../specs/2026-12-08-eval-http-oss-benchmark-design.md).
Source material (machine-local, read-only): the labelling kit (`cases-*.yaml`, `labeling-brief.md`,
`review.md`, `workspaces.yaml`, `index.yaml`, `tools/run.sh`, `tools/analyze.py`, pinned commits).

## Global constraints

- Public repo: no personal paths, host names or employer names anywhere under `bench/` (grep gate in
  Task 5). Machine paths become `${BENCH_SRC}`; endpoints come from environment variables.
- Numbers in `RESULTS.md` and the README come only from `results/*.json` produced by `main` (record the
  ProjectLens commit in `RESULTS.md`).
- `analyze.py` uses the Python standard library only and is deterministic over its inputs.
- Shell scripts: `set -euo pipefail`, shellcheck-clean, work on macOS and Linux bash.
- Commit messages: one line, no trailer.

## Task 1: fetch and index scaffolding

Create `bench/eval-http-oss/` with `repos.lock` (workspace, member, URL, commit for eShop, Airflow,
Sentry, Snuba, Launchpad), `fetch.sh` (shallow-fetches each pinned commit into `$BENCH_SRC`, default
`./src`, verifies `HEAD`; renders `workspaces.yaml` from `workspaces.template.yaml`), the template,
`index.yaml` (code stage only), and a `.gitignore` for `src/` and the rendered `workspaces.yaml`.
**Done when**: `./fetch.sh` into a temp dir yields five checkouts at the pinned commits and a valid
registry; `lens index --workspace eshop` with it succeeds.

## Task 2: cases and label documentation

Copy the three adjudicated cases files into `cases/` (keep ids, tags and `# why`; check no machine paths).
Write `LABELS.md` (method, agreement, maintainer review, J1–J7 with the ruling taken, dropped cases,
tag glossary) and `labeling-brief.md` (placeholders for paths).
**Done when**: `lens eval-http --cases cases/eshop.yaml --deciders rules` runs against the fetched
workspace with 0 parse errors; the grep gate finds nothing.

## Task 3: run and analyze scripts

`run.sh`: the run matrix from the design (`rules`, `qwen3c30`, `nimble`, `nimble-mac` × normal/`--oracle`
× 3 workspaces), selectable by argument, writing `results/<run>[-oracle]-<workspace>.json` and stderr to
`results/logs/` (git-ignored). `analyze.py`: port the kit's analysis to read `results/` and `cases/`,
add the oracle pairing (normal vs oracle per decider) and a with/without `dev-tool` line, and write
`RESULTS.md` with the ProjectLens commit. Unit-check `analyze.py` on two small synthetic reports
(Wilson interval and sign test values match hand-computed ones).
**Done when**: `./run.sh rules` and `python3 analyze.py` produce a `RESULTS.md`.

## Task 4: re-run on main (controller, GPU)

Build `lens` from `main`, fetch, index the three workspaces, run the full matrix (GPU host through the
existing tunnel, Mac locally), commit `results/*.json` and the generated `RESULTS.md`.
**Done when**: every run exits 0; decision errors are reported in `RESULTS.md`, not hidden.

## Task 5: README, docs and gate

`README.md` (what and why, prerequisites, the four commands, headline table from `RESULTS.md`, limits,
licences). Link it from `docs/operations.md` (HTTP evaluation section) and add a Done row in
`docs/tasks.md`. Grep gate: no `/Users/`, `/home/`, private host names or employer names under `bench/`.
Move this design and plan to `docs/history/superpowers/` in the same PR.
**Done when**: final review clean; PR open with CI green.
