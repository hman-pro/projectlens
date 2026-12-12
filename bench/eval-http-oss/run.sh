#!/usr/bin/env bash
# Run the eval-http OSS benchmark matrix.
# Usage: ./run.sh <target>...
#   targets: candidates rules qwen3c30 nimble nimble-mac all-gpu (= qwen3c30 nimble)
#            rules-reextract (the rules decider on the text path, `--reextract`, no value sets; reports go to
#              results/reextract/ and are the "before" side of RESULTS.md's spec 011 section)
#            all (= rules + all-gpu; nimble-mac is left out, it needs a local Ollama)
# Each decider target runs a normal and an --oracle run for eshop, airflow and sentry.
# Env: LENS (binary, default ../../bin/lens), PROJECTLENS_REGISTRY (default ./workspaces.yaml),
#      PROJECTLENS_DATABASE_URL, QWEN_ENDPOINT, AUTOTRUST_ENDPOINT, MAC_ENDPOINT
#      (endpoints default to http://localhost:11434).
set -euo pipefail

DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$DIR/../.." && pwd)"
LENS="${LENS:-$REPO_ROOT/bin/lens}"
export PROJECTLENS_REGISTRY="${PROJECTLENS_REGISTRY:-$DIR/workspaces.yaml}"
QWEN_ENDPOINT="${QWEN_ENDPOINT:-http://localhost:11434}"
AUTOTRUST_ENDPOINT="${AUTOTRUST_ENDPOINT:-http://localhost:11434}"
MAC_ENDPOINT="${MAC_ENDPOINT:-http://localhost:11434}"
WORKSPACES="eshop airflow sentry"
RESULTS="$DIR/results"
LOGS="$RESULTS/logs"
FAILED=0

mkdir -p "$LOGS"

# The commit of the ProjectLens code that runs: the last commit touching anything outside the
# benchmark package and docs (survives a squash-merge of bench-only changes), plus -dirty when that
# code, or the benchmark cases, have uncommitted changes. It goes to results/projectlens-commit.txt as
# one line per distinct value; a second line means runs from different commits, and analyze.py then
# prints MIXED COMMITS at the top of RESULTS.md.
record_commit() {
  local sha code_dirty cases_dirty
  sha="$(git -C "$REPO_ROOT" log -1 --format=%H -- . ':(exclude)bench/eval-http-oss' ':(exclude)docs')"
  code_dirty="$(git -C "$REPO_ROOT" status --porcelain -- . ':(exclude)bench/eval-http-oss' ':(exclude)docs')"
  cases_dirty="$(git -C "$REPO_ROOT" status --porcelain -- bench/eval-http-oss/cases)"
  if [ -n "$code_dirty" ] || [ -n "$cases_dirty" ]; then sha="$sha-dirty"; fi
  touch "$RESULTS/projectlens-commit.txt"
  if ! grep -qxF "$sha" "$RESULTS/projectlens-commit.txt"; then
    echo "$sha" >>"$RESULTS/projectlens-commit.txt"
  fi
}

# run_one NAME WORKSPACE [lens eval-http flags...]
run_one() {
  local name="$1" ws="$2" start code=0
  shift 2
  start="$(date +%s)"
  "$LENS" eval-http --workspace "$ws" --cases "$DIR/cases/$ws.yaml" --timeout 5m --json "$@" \
    >"$RESULTS/$name-$ws.json" 2>"$LOGS/$name-$ws.stderr" || code=$?
  echo "$name-$ws exit $code $(($(date +%s) - start))s" >>"$LOGS/runs.log"
  if [ "$code" -ne 0 ]; then
    echo "FAILED: $name-$ws (exit $code), see results/logs/$name-$ws.stderr" >&2
    rm -f "$RESULTS/$name-$ws.json"
    FAILED=1
  fi
}

# run_matrix NAME [decider flags...]: normal and --oracle run for every workspace.
run_matrix() {
  local name="$1" ws
  shift
  for ws in $WORKSPACES; do
    run_one "$name" "$ws" "$@"
    run_one "$name-oracle" "$ws" --oracle "$@"
  done
}

# run_reextract: the rules decider on the text path, one normal run per workspace, into results/reextract/.
run_reextract() {
  local ws start code=0
  mkdir -p "$RESULTS/reextract"
  for ws in $WORKSPACES; do
    start="$(date +%s)"
    "$LENS" eval-http --workspace "$ws" --cases "$DIR/cases/$ws.yaml" --timeout 5m --json --deciders rules --reextract \
      >"$RESULTS/reextract/rules-$ws.json" 2>"$LOGS/rules-reextract-$ws.stderr" || code=$?
    echo "rules-reextract-$ws exit $code $(($(date +%s) - start))s" >>"$LOGS/runs.log"
    if [ "$code" -ne 0 ]; then
      echo "FAILED: rules-reextract-$ws (exit $code), see results/logs/rules-reextract-$ws.stderr" >&2
      rm -f "$RESULTS/reextract/rules-$ws.json"
      FAILED=1
      code=0
    fi
  done
}

run_candidates() {
  local ws code=0
  for ws in $WORKSPACES; do
    rm -f "$LOGS/candidates-$ws.yaml"
    "$LENS" eval-http candidates --workspace "$ws" --out "$LOGS/candidates-$ws.yaml" || code=$?
    # The depth file lists every endpoint per caller (spec 010 R7); analyze.py ranks turns it
    # into results/depth.tsv, the recall-by-depth curve.
    rm -f "$LOGS/depth-$ws.yaml"
    "$LENS" eval-http candidates --workspace "$ws" --shortlist-size 0 --out "$LOGS/depth-$ws.yaml" || code=$?
    if [ "$code" -ne 0 ]; then
      echo "FAILED: candidates or depth file of $ws (exit $code)" >&2
      FAILED=1
      code=0
    fi
  done
  python3 "$DIR/analyze.py" ranks
}

run_target() {
  case "$1" in
    candidates) run_candidates ;;
    rules-reextract) run_reextract ;;
    rules) run_matrix rules --deciders rules ;;
    qwen3c30) run_matrix qwen3c30 --deciders qwen --qwen-model qwen3-coder:30b --qwen-endpoint "$QWEN_ENDPOINT" ;;
    nimble) run_matrix nimble --deciders autotrust --autotrust-model nimble:9b --autotrust-endpoint "$AUTOTRUST_ENDPOINT" ;;
    nimble-mac) run_matrix nimble-mac --deciders autotrust --autotrust-model nimble:9b --autotrust-endpoint "$MAC_ENDPOINT" ;;
    all-gpu) run_target qwen3c30; run_target nimble ;;
    all) run_target rules; run_target all-gpu ;;
    *) echo "unknown target: $1" >&2; exit 2 ;;
  esac
}

if [ "$#" -eq 0 ]; then
  echo "usage: $0 <candidates|rules|rules-reextract|qwen3c30|nimble|nimble-mac|all-gpu|all>..." >&2
  exit 2
fi

for target in "$@"; do
  case "$target" in
    candidates | rules | rules-reextract | qwen3c30 | nimble | nimble-mac | all-gpu | all) ;;
    *) echo "unknown target: $target" >&2; exit 2 ;;
  esac
done
record_commit
for target in "$@"; do
  run_target "$target"
done
exit "$FAILED"
