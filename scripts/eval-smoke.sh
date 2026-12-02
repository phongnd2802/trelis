#!/usr/bin/env bash
# The CI smoke eval (#53): a 50-question MultiHop-RAG subset against a
# throwaway Trelis on :8090, with a BM25 retrieval run (Recall@10) and a
# Pipeline Answer run graded for faithfulness.
#
# Embeddings are answered by the record/replay proxy's fake embedding role, so
# they are deterministic, free and never need a fixture. Chat and judge calls
# come from the committed fixtures in eval/smoke/fixtures when replaying, and
# are paid once and recorded there when recording. A replay miss is a hard
# failure: the fixtures are part of the repo, so a prompt or Chunk change must
# re-record them rather than silently reach a provider.
#
# The corpus is fetched at run time and never committed. The throwaway Trelis
# has its own database and Temporal task queues (scripts/smoke-env.sh), and
# its admin CLI creates a fresh Principal and key for the harness. The script
# rebuilds the BM25 index after ingest, so two fresh databases rank the same
# way: the replayed chat prompts are built in retrieval order. Everything is
# torn down on exit, success or failure.
#
# Usage:
#   scripts/eval-smoke.sh record [--out DIR]   # paid: records chat/judge fixtures
#   scripts/eval-smoke.sh replay [--out DIR]   # fixtures only: a miss fails
#
# `--out` is the results directory (default .scratch/eval-smoke/results). Both
# runs write under it: <out>/retrieval/bm25.jsonl and <out>/answer/bm25.jsonl.
#
# record needs the chat and judge providers in .local/models.env and
# .local/eval.env (the same files `make dev` and scripts/eval-stack.sh use) and
# is run by a human. replay needs no provider key: it sets dummy keys and
# reads the chat model from the recorded fixtures; the judge model comes from
# the Judge Specs in eval/judges.
#
# Needs `make dev-up` for Postgres, Temporal and object storage, plus `jq`.
# Logs and pids live in .scratch/eval-smoke/.
set -euo pipefail

usage() {
  sed -n '/^# Usage:/,/^#$/p' "$0" | sed -e '$d' -e 's/^# \{0,1\}//' >&2
  exit 64
}

root=$(git rev-parse --show-toplevel)
cd "$root"

mode=${1:-}
case "$mode" in record|replay) ;; *) usage ;; esac
shift
out=.scratch/eval-smoke/results
while [ $# -gt 0 ]; do
  case "$1" in
    --out)
      [ $# -ge 2 ] || usage
      out=$2
      shift 2
      ;;
    *) usage ;;
  esac
done

state=.scratch/eval-smoke
fixtures=eval/smoke/fixtures
proxy_addr=127.0.0.1:4100
base_url=http://127.0.0.1:8090
name=eval_smoke
mkdir -p "$state" "$out" "$fixtures"

alive() { [ -f "$state/$1.pid" ] && kill -0 "$(cat "$state/$1.pid")" 2>/dev/null; }

stop() {
  local target=$1 pid
  local pidfile="$state/$target.pid"
  [ -f "$pidfile" ] || return 0
  pid=$(cat "$pidfile")
  # Trelis runs under `go run`, whose compiled child lives in the same process
  # group (it is started with setsid). Killing only the go command's pid would
  # leave the server holding :8090, so signal the group as well.
  kill -TERM -- "-$pid" 2>/dev/null || kill -TERM "$pid" 2>/dev/null || true
  timeout 20 bash -c "while kill -0 $pid 2>/dev/null || kill -0 -- -$pid 2>/dev/null; do sleep 0.2; done" || {
    kill -KILL "$pid" 2>/dev/null || true
    kill -KILL -- "-$pid" 2>/dev/null || true
  }
  rm -f "$pidfile"
  echo "stopped $target ($pid)" >&2
}

teardown() {
  local status=$?
  trap - EXIT INT TERM
  stop trelis
  stop proxy
  scripts/smoke-env.sh down "$name" >&2 || true
  exit "$status"
}
trap teardown EXIT INT TERM

report_dead() {
  local target=$1
  echo "eval-smoke.sh: $target exited; last lines of $state/$target.log:" >&2
  tail -15 "$state/$target.log" >&2
  exit 1
}

# wait_for <seconds> <description> <command...> polls until the command
# succeeds, or reports the log of whatever died.
wait_for() {
  local seconds=$1 what=$2; shift 2
  local deadline=$(( $(date +%s) + seconds ))
  until "$@" >/dev/null 2>&1; do
    for target in proxy trelis; do
      if [ -f "$state/$target.pid" ] && ! alive "$target"; then
        report_dead "$target"
      fi
    done
    [ "$(date +%s)" -lt "$deadline" ] || { echo "eval-smoke.sh: timed out waiting for $what" >&2; exit 1; }
    sleep 0.5
  done
}

# miss_count prints the number of replay misses the proxy logged this run.
miss_count() {
  if [ -f "$fixtures/misses.jsonl" ]; then
    wc -l < "$fixtures/misses.jsonl" | tr -d ' '
  else
    printf '0\n'
  fi
}

# fail_on_misses exits with the re-record instructions when the proxy missed.
fail_on_misses() {
  local count=$1
  [ "$count" -gt 0 ] || return 0
  echo "Smoke fixtures are missing for $count model calls. Re-record locally with: scripts/eval-smoke.sh record (needs the chat and judge keys in .local/models.env and .local/eval.env), then commit eval/smoke/fixtures." >&2
  exit 1
}

# fixture_model <role> <fallback> prints the one model recorded for a role, or
# the fallback when the tree has no fixture for it yet. More than one model is
# ambiguous: replay would miss whichever one it did not pick.
fixture_model() {
  local role=$1 fallback=$2 models
  models=$(jq -r --arg role "$role" '
    [.[] | select(.role == $role) | .model // empty] | unique | .[]
  ' <<<"$fixture_json")
  if [ -z "$models" ]; then
    printf '%s\n' "$fallback"
    return 0
  fi
  if [ "$(printf '%s\n' "$models" | wc -l)" -gt 1 ]; then
    echo "eval-smoke.sh: role $role has fixtures for more than one model ($(printf '%s' "$models" | tr '\n' ' ')); re-record with scripts/eval-smoke.sh record" >&2
    exit 1
  fi
  printf '%s\n' "$models"
}

if ! command -v jq >/dev/null 2>&1; then
  echo "eval-smoke.sh: jq is required to read the fixture summary" >&2
  exit 1
fi

if curl -fsS -m 2 "$base_url/healthz" >/dev/null 2>&1; then
  echo "eval-smoke.sh: something already serves $base_url; stop it first" >&2
  exit 1
fi
if curl -s -o /dev/null -m 2 "http://$proxy_addr/"; then
  echo "eval-smoke.sh: something already serves http://$proxy_addr; stop it first" >&2
  exit 1
fi

if [ "$mode" = record ]; then
  for file in .local/models.env .local/eval.env; do
    if [ ! -f "$file" ]; then
      echo "eval-smoke.sh: record needs $file for the chat and judge providers" >&2
      exit 1
    fi
  done
  set -a
  . ./.local/models.env
  . ./.local/eval.env
  set +a
  chat_upstream=${EVAL_CHAT_UPSTREAM:-${TRELIS_MODELS_CHAT_BASE_URL:-}}
  judge_upstream=${EVAL_JUDGE_UPSTREAM:-${TRELIS_EVAL_JUDGE_BASE_URL:-}}
  require_record_var() {
    if [ -z "${!1:-}" ]; then
      echo "eval-smoke.sh: record needs $1 for $2" >&2
      exit 1
    fi
  }
  require_record_var TRELIS_MODELS_CHAT_MODEL "the chat model"
  require_record_var TRELIS_MODELS_CHAT_API_KEY "the chat provider key"
  require_record_var TRELIS_EVAL_JUDGE_API_KEY "the judge provider key"
  if [ -z "$chat_upstream" ]; then
    echo "eval-smoke.sh: record needs the chat provider in EVAL_CHAT_UPSTREAM or TRELIS_MODELS_CHAT_BASE_URL" >&2
    exit 1
  fi
  if [ -z "$judge_upstream" ]; then
    echo "eval-smoke.sh: record needs the judge provider in EVAL_JUDGE_UPSTREAM or TRELIS_EVAL_JUDGE_BASE_URL" >&2
    exit 1
  fi
  case "$chat_upstream" in
    "http://$proxy_addr"*) echo "eval-smoke.sh: the chat upstream $chat_upstream is the proxy itself" >&2; exit 1 ;;
  esac
  case "$judge_upstream" in
    "http://$proxy_addr"*) echo "eval-smoke.sh: the judge upstream $judge_upstream is the proxy itself" >&2; exit 1 ;;
  esac
fi

uv sync --project eval -q
fixture_json=$(eval/.venv/bin/trelis-eval proxy fixtures --json --fixtures "$fixtures") || exit 1

if [ "$mode" = record ]; then
  chat_model=$TRELIS_MODELS_CHAT_MODEL
  chat_key=$TRELIS_MODELS_CHAT_API_KEY
  judge_key=$TRELIS_EVAL_JUDGE_API_KEY
else
  chat_model=$(fixture_model chat smoke-chat)
  chat_key=smoke-replay
  judge_key=smoke-replay
fi
embedding_model=smoke-fake-embedding

# A previous crashed run may have left the throwaway database behind; the
# Principal below is created fresh, so start from an empty one.
scripts/smoke-env.sh down "$name" >/dev/null 2>&1 || true
smoke_env=$(scripts/smoke-env.sh up "$name")
eval "$smoke_env"

rm -f "$fixtures/misses.jsonl"
if [ "$mode" = record ]; then
  # A recording replaces the committed tree, so a model or prompt change
  # cannot leave fixtures for two models behind. README.md and .gitignore stay.
  find "$fixtures" -mindepth 1 -maxdepth 1 -type d -exec rm -rf {} +
fi
proxy_args=(proxy --mode "$mode" --fake embedding --fixtures "$fixtures" --listen "$proxy_addr")
if [ "$mode" = record ]; then
  proxy_args+=(--upstream "chat=$chat_upstream" --upstream "judge=$judge_upstream")
fi
nohup eval/.venv/bin/trelis-eval "${proxy_args[@]}" >"$state/proxy.log" 2>&1 &
echo $! > "$state/proxy.pid"
# Any HTTP answer (a GET is a 405) means the proxy bound its port.
wait_for 20 "the proxy on $proxy_addr" curl -s -o /dev/null -m 2 "http://$proxy_addr/"

# The rerank role is unused by the two runs, so make sure an exported role from
# .local/models.env cannot turn into an unrecorded call.
unset TRELIS_MODELS_RERANK_BASE_URL TRELIS_MODELS_RERANK_MODEL TRELIS_MODELS_RERANK_API_KEY
export TRELIS_MODELS_EMBEDDING_BASE_URL="http://$proxy_addr/embedding"
export TRELIS_MODELS_EMBEDDING_MODEL="$embedding_model"
export TRELIS_MODELS_EMBEDDING_API_KEY=smoke-fake
export TRELIS_MODELS_CHAT_BASE_URL="http://$proxy_addr/chat"
export TRELIS_MODELS_CHAT_MODEL="$chat_model"
export TRELIS_MODELS_CHAT_API_KEY="$chat_key"
# The recorded fixtures use one protocol; pin the default so a developer's
# responses-protocol setting cannot make replay look for another path.
export TRELIS_MODELS_CHAT_PROTOCOL=openai-completions

# Its own session, so teardown can kill the whole `go run` process tree.
# The replay runs a retrieval Ablation Run, which refuses estimated Chunk
# sizes, so the server links the pinned tokenizer.
scripts/fetch-tokenizer.sh >/dev/null
tokenizer_lib=$(scripts/fetch-tokenizer.sh --print-lib-dir)
nohup setsid env CGO_ENABLED=1 CGO_LDFLAGS="-L$tokenizer_lib" \
  go run -tags hftokenizers -ldflags "-X github.com/phongnd2802/trelis/internal/buildinfo.Revision=$(scripts/revision.sh)" \
  ./cmd/server -config config/trelis.yaml >"$state/trelis.log" 2>&1 &
echo $! > "$state/trelis.pid"
wait_for 180 "Trelis at $base_url/readyz" curl -fsS -m 2 "$base_url/readyz"

# A fresh Principal owns the smoke corpus, and the harness authenticates as it.
go run ./cmd/server -config config/trelis.yaml admin principal create "$name" >/dev/null
key_line=$(go run ./cmd/server -config config/trelis.yaml admin key create "$name")
export TRELIS_API_KEY=$(printf '%s\n' "$key_line" | cut -f2)
if [ -z "$TRELIS_API_KEY" ]; then
  echo "eval-smoke.sh: admin key create printed no key" >&2
  exit 1
fi

export TRELIS_BASE_URL="$base_url"
export TRELIS_EVAL_MODEL_MODE="$mode"
export TRELIS_EVAL_JUDGE_BASE_URL="http://$proxy_addr/judge"
export TRELIS_EVAL_JUDGE_API_KEY="$judge_key"

uv run --project eval trelis-eval multihop fetch
uv run --project eval trelis-eval multihop ingest \
  --sample stratified --questions 50 --seed 1 --extra-docs 0 \
  --golden-out "$state/golden.jsonl" --manifest-out "$state/manifest.jsonl"

# Ingest inserts each Chunk and then updates its embedding, and pg_search's
# index counts the replaced rows until a merge removes them. Those dead rows
# make BM25 scores differ between two fresh databases, which would change the
# replay's ranking and every chat prompt built from it. Rebuilding the index
# leaves only the live Chunks, so both replay runs see the same scores.
docker compose -f compose.dev.yaml exec -T postgres \
  psql -U trelis -d "$TRELIS_POSTGRES_DBNAME" -qAt -c "REINDEX INDEX chunks_bm25_idx" >/dev/null

# The run ids double as the gate's per-run subdirectories; clear only those,
# so a re-run does not trip over its own earlier results.
rm -rf "$out/retrieval" "$out/answer"

retrieval_status=0
uv run --project eval trelis-eval retrieval run \
  --golden "$state/golden.jsonl" --manifest "$state/manifest.jsonl" \
  --config bm25 --model-mode "$mode" --concurrency 1 \
  --out-dir "$out" --run-id retrieval || retrieval_status=$?
fail_on_misses "$(miss_count)"
if [ "$retrieval_status" -ne 0 ]; then
  echo "eval-smoke.sh: retrieval run failed (exit $retrieval_status); see $state/trelis.log and $state/proxy.log" >&2
  exit 1
fi

answer_status=0
uv run --project eval trelis-eval answer run \
  --golden "$state/golden.jsonl" --manifest "$state/manifest.jsonl" \
  --config bm25 --graders faithfulness --model-mode "$mode" --concurrency 1 \
  --out-dir "$out" --run-id answer || answer_status=$?
fail_on_misses "$(miss_count)"
if [ "$answer_status" -ne 0 ]; then
  echo "eval-smoke.sh: answer run failed (exit $answer_status); see $state/trelis.log and $state/proxy.log" >&2
  exit 1
fi

cat >&2 <<EOF
smoke eval ($mode): 50 questions, bm25 retrieval and faithfulness answer runs -> $out
logs: $state/trelis.log, $state/proxy.log
EOF
