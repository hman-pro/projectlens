# eval-http on open-source code

A public benchmark for `lens eval-http`: given an HTTP client call in one place, can a decider name the server
endpoint it reaches? It runs on three public codebases, so anyone can fetch the same code at the same commits and
reproduce the numbers.

## What it measures

Each case is one HTTP client call (found by the indexer) with a hand-checked answer: the endpoint it reaches, or
`none` when it reaches no endpoint in the workspace. A decider sees the call and a shortlist of candidate endpoints
and picks one or `none`. Links never cross languages. Two things can go wrong, so each run is scored twice: normally
(the shortlist comes from retrieval, so a missing answer is a retrieval miss) and with `--oracle` (the answer is
always on the shortlist, so only the decision is measured). `analyze.py` pairs the two runs.

Deciders: `rules` (no model), `qwen3-coder:30b` (`num_ctx` 32768), and `nimble:9b`, run on a 24 GB GPU and on an
Apple-silicon laptop. The workspaces are eShop (C#), Apache Airflow (Python) and Sentry with Snuba and Launchpad
(Python). The command, flags and report are documented in
[docs/operations.md](../../docs/operations.md#http-evaluation-experimental).

## Results

Run on ProjectLens commit `b0212f3`. All workspaces, 146 scored cases; recall counts correct links over scored link
cases. "Oracle" means the expected endpoint was placed within the first 15 candidates.

| Decider | Precision [95%] | Recall [95%] | Recall, oracle [95%] |
|---|---|---|---|
| rules | 0.84 [0.62-0.94] | 0.19 [0.12-0.28] | 0.19 [0.12-0.28] |
| qwen3c30 | 0.88 [0.73-0.95] | 0.35 [0.26-0.45] | 0.42 [0.32-0.52] |
| nimble (GPU) | 0.79 [0.69-0.87] | 0.70 [0.59-0.78] | 0.90 [0.81-0.94] |
| nimble-mac | 0.80 [0.70-0.88] | 0.71 [0.61-0.79] | 0.91 [0.83-0.95] |

Retrieval still caps recall: with the answer placed within the first 15 candidates, nimble's recall goes from 0.70 to 0.90.
nimble beats qwen3c30 in a paired sign test (30 cases against 5, p<0.0001), while the GPU and laptop runs of nimble do not
differ (p=0.5; the same outcome on 144 of 146 cases). qwen3c30 answers none on many cases it could link, and its answers vary
between identical runs. 14 stale cases (Airflow 2, Sentry 12) are reported and not scored, and Sentry has 1 scored link case,
so its rows say little.

The full tables (per workspace, per tag, oracle pairing, latency, calibration) are in [RESULTS.md](RESULTS.md). The
`model_linked` score cutoff of the cross-service link step, and how it was measured, is in [CUTOFF.md](CUTOFF.md).

## Prerequisites

- Go toolchain; `make build` at the repository root (builds `bin/lens`).
- Postgres, for example `make docker-up`, with its URL exported:
  `export PROJECTLENS_DATABASE_URL=postgres://projectlens:projectlens@localhost:5433/projectlens?sslmode=disable`
  (the compose default, see [docs/operations.md](../../docs/operations.md#setup)).
- Ollama with `qwen3-embedding:0.6b`. `eval-http` does not use embeddings, but `lens reindex` embeds chunks anyway
  and fails at that step without the model. Model runs also need the decider models on their hosts.
- Python 3.9 or newer (standard library only), git, and about 1 GB of disk for the checkouts in `_src/`.

## Run it

```bash
cd bench/eval-http-oss
./fetch.sh                  # pinned shallow checkouts into ./_src, renders workspaces.yaml

# once on a fresh database: migrates and indexes the eshop workspace
../../bin/lens bootstrap --registry workspaces.yaml --workspace eshop

for w in airflow sentry; do
  ../../bin/lens reindex --full --registry workspaces.yaml --workspace "$w"
done

./run.sh candidates rules   # shortlists (results/logs), results/ranks.tsv and the rules decider
python3 analyze.py          # writes RESULTS.md
```

The text-path comparison for spec 011 (the rules decider with `--reextract`, no value sets; reports go to
`results/reextract/`, and `analyze.py` reads them for the before/after counts):

```bash
./run.sh rules-reextract
```

Model deciders (each target runs a normal and an `--oracle` run per workspace):

```bash
QWEN_ENDPOINT=http://<gpu-host>:11434 AUTOTRUST_ENDPOINT=http://<gpu-host>:11434 ./run.sh all-gpu
MAC_ENDPOINT=http://localhost:11434 ./run.sh nimble-mac
```

`run.sh` takes `candidates rules rules-reextract qwen3c30 nimble nimble-mac all-gpu all`; see its header for the environment
variables. It records the ProjectLens commit in `results/projectlens-commit.txt`.

## Check the numbers without a GPU

`analyze.py` reads only the committed `results/` and `cases/`, so the published tables regenerate exactly:

```bash
python3 analyze.py
git diff --exit-code RESULTS.md
python3 -m unittest test_analyze
```

## Limits

- 160 cases (eShop 46, Airflow 83, Sentry 31). Per-workspace counts are small; read the Wilson 95% intervals, not
  just the point values.
- Labels come from two AI labelers and a maintainer review ([LABELS.md](LABELS.md), [labeling-brief.md](labeling-brief.md)).
- Stale cases, where the extractor does not see the caller or the endpoint, are reported and not scored.
- Latency is per host, and Ollama caches repeated prompts: nimble-mac (oracle) on sentry shows a p50 of 32 ms
  against 3494 ms in the normal run. Compare latency on normal runs.
- `fetch.sh` renders `workspaces.yaml` for the `BENCH_SRC` it is run with. After fetching elsewhere, re-run
  `./fetch.sh` with the directory you index from.
- Model output varies across hosts and Ollama versions. Each configuration was run once.

## Licences

The files in this directory are under the ProjectLens licence ([LICENSE](../../LICENSE)). The fetched code stays under
its own licences: eShop MIT, Apache Airflow Apache-2.0, Sentry, Snuba and Launchpad FSL-1.1-Apache-2.0. It is not
redistributed: `_src/` is gitignored, and cases hold repository-relative paths, line numbers and one-line evidence
notes.

## Layout

| Path | Role |
|---|---|
| `fetch.sh` | Fetches the pinned checkouts into `_src/` (the `_` keeps Go tooling out of them) and renders `workspaces.yaml` |
| `repos.lock` | Workspace, member, directory, URL and commit of each checkout |
| `workspaces.template.yaml` | Registry template; `fetch.sh` fills in the checkout paths |
| `index.yaml` | Index config shared by the workspaces (code stage, no summaries) |
| `cases/` | Labelled cases, one file per workspace |
| `LABELS.md` | How labels were produced and adjudicated |
| `labeling-brief.md` | The brief the labelers worked from |
| `run.sh` | Runs the decider matrix and writes `results/` |
| `analyze.py` | Turns `results/` into `RESULTS.md` (Wilson intervals, oracle pairing, sign tests) |
| `test_analyze.py` | Unit tests for `analyze.py` |
| `results/` | Raw `lens eval-http --json` reports, logs, ranks and the commit stamp |
| `RESULTS.md` | Generated results |
| `cutoff.py` | Measures the `model_linked` cutoff from per-case `--json` answers (research R7 of spec 009) |
| `test_cutoff.py` | Unit tests for `cutoff.py` |
| `CUTOFF.md` | The measured cutoff, its method and the public-set numbers |
