#!/usr/bin/env bash
# The Trelis an Ablation Run talks to: the service built from this checkout,
# with its embedding role routed through the record/replay model proxy (#41),
# so a paid embedding is made once and every later run replays it for free.
# `--rerank` routes the rerank role the same way (#157), so a rerank call is
# paid once and replayed after that. `--chat` routes the chat role (answers,
# agent steps, query rewrite, decomposition, HyDE), and `--judge` routes the
# harness's judge, so an answer run is paid once and replays for free.
# It serves the dev database (the ingested Benchmark Corpus) on :8080, in
# place of `make dev`, and runs in the background until `down`.
#
# Before it starts the proxy or Trelis, `up` prints each routed role's model
# and how many fixtures are already recorded for that role and model (#166).
# The model is part of every request, so a changed one turns a record run into
# paid calls and a replay run into misses: a role whose fixtures were all
# recorded with another model warns, since every call for the configured
# model will be paid (record) or miss (replay).
#
# Usage:
#   scripts/eval-stack.sh up record [--rerank] [--chat] [--judge]   # paid calls go upstream once and are stored
#   scripts/eval-stack.sh up passthrough [--rerank] [--chat] [--judge]  # paid calls go upstream, nothing is stored
#   scripts/eval-stack.sh up replay [--rerank] [--chat] [--judge]   # fixtures only: a missing one is an error
#   scripts/eval-stack.sh proxy-restart <record|replay|passthrough> [--rerank] [--chat] [--judge]
#   scripts/eval-stack.sh down
#   scripts/eval-stack.sh status
#
# `proxy-restart` stops only the proxy and starts it again on the same
# address in another mode, leaving Trelis up: a chunking ablation ingests with
# passthrough, then switches to record or replay for its query embeddings. It
# takes the same role flags, validation and fixture summary as `up`.
#
# `up` prints the line an Ablation Run needs, `export TRELIS_EVAL_MODEL_MODE=<mode>`
# (record with `up record`, replay with `up replay`, passthrough with
# `up passthrough`): the harness records the mode in its results header, and
# the report shows latency only for live and passthrough runs: a record run
# mixes recorded upstream calls with replayed ones, and a replay run replays
# every call.
#
# Needs make dev-up and jq.
#
# Environment:
#   EVAL_TRELIS_URL          Trelis URL to wait for (default http://localhost:8080)
#   EVAL_STATE_DIR           pids, logs, the built binary and usage.jsonl
#                            (default .scratch/eval-stack)
#   EVAL_PROXY_ADDR          proxy listen address (default 127.0.0.1:4100)
#   EVAL_FIXTURES            fixture tree (default eval/fixtures/models, gitignored)
#   EVAL_EMBEDDING_UPSTREAM  record/passthrough mode's embedding provider
#                            (default https://openrouter.ai/api/v1)
#   EVAL_RERANK_UPSTREAM     record/passthrough mode's rerank provider, read with --rerank
#                            (default https://openrouter.ai/api/v1)
#   TRELIS_MODELS_EMBEDDING_API_KEY  record/passthrough: the provider key, which
#                            Trelis sends and the proxy forwards
#   TRELIS_MODELS_RERANK_API_KEY     record/passthrough with --rerank: the same for
#                            the rerank provider
#   EVAL_CHAT_UPSTREAM       record/passthrough mode's chat provider, read with --chat
#                            (default TRELIS_MODELS_CHAT_BASE_URL)
#   TRELIS_MODELS_CHAT_API_KEY       record/passthrough with --chat: the chat key
#   EVAL_JUDGE_UPSTREAM      record/passthrough mode's judge provider, read with --judge
#                            (default TRELIS_EVAL_JUDGE_BASE_URL: export
#                            .local/eval.env before `up`). `up` then prints the
#                            TRELIS_EVAL_JUDGE_BASE_URL the harness must use;
#                            the harness still sends TRELIS_EVAL_JUDGE_API_KEY.
#                            The judge model comes from the Judge Specs in eval/judges.
#   TRELIS_MODELS_<ROLE>_MODEL  the model Trelis will send for a routed role;
#                            `up` reports it, falling back to that role's
#                            `model:` under `models:` in config/trelis.yaml
#   TRELIS_POSTGRES_DBNAME   passes through to Trelis unchanged, so
#                            scripts/smoke-env.sh can point an isolated instance
#                            at its own database
#   .local/models.env        exported for `up` when present; the environment
#                            wins over the file (unlike `make dev`)
#   any other TRELIS_* setting is passed to Trelis unchanged
#
# Every answered model call is appended to $EVAL_STATE_DIR/usage.jsonl, one
# JSON object per line. The chunking ablation sums it per role and model to
# price each variant's ingest embeddings.
#
# Needs `make dev-up`. Logs and pids live in $EVAL_STATE_DIR.
set -euo pipefail

usage() {
  sed -n '/^# Usage:/,/^#$/p' "$0" | sed -e '$d' -e 's/^# \{0,1\}//' >&2
  exit 64
}

root=$(git rev-parse --show-toplevel)
cd "$root"

state=${EVAL_STATE_DIR:-.scratch/eval-stack}
fixtures=${EVAL_FIXTURES:-eval/fixtures/models}
proxy_addr=${EVAL_PROXY_ADDR:-127.0.0.1:4100}
upstream=${EVAL_EMBEDDING_UPSTREAM:-https://openrouter.ai/api/v1}
rerank_upstream=${EVAL_RERANK_UPSTREAM:-https://openrouter.ai/api/v1}
trelis_url=${EVAL_TRELIS_URL:-http://localhost:8080}
usage_log=$state/usage.jsonl

alive() { [ -f "$state/$1.pid" ] && kill -0 "$(cat "$state/$1.pid")" 2>/dev/null; }

stop() {
  local name=$1 pid
  alive "$name" || { rm -f "$state/$name.pid"; return 0; }
  pid=$(cat "$state/$name.pid")
  kill -TERM "$pid"
  timeout 20 bash -c "while kill -0 $pid 2>/dev/null; do sleep 0.2; done" || kill -KILL "$pid" 2>/dev/null || true
  rm -f "$state/$name.pid"
  echo "stopped $name ($pid)" >&2
}

# report_dead <name> prints the tail of a dead process's log and exits.
report_dead() {
  local name=$1
  echo "eval-stack.sh: $name exited; last lines of $state/$name.log:" >&2
  tail -15 "$state/$name.log" >&2
  exit 1
}

# wait_for <seconds> <description> <command...> polls until the command
# succeeds, or reports the log of whatever died.
wait_for() {
  local seconds=$1 what=$2; shift 2
  local deadline=$(( $(date +%s) + seconds ))
  until "$@" >/dev/null 2>&1; do
    for name in proxy trelis; do
      if [ -f "$state/$name.pid" ] && ! alive "$name"; then
        report_dead "$name"
      fi
    done
    [ "$(date +%s)" -lt "$deadline" ] || { echo "eval-stack.sh: timed out waiting for $what" >&2; exit 1; }
    sleep 0.5
  done
}

# role_model <role> prints the model Trelis will send for one role:
# TRELIS_MODELS_<ROLE>_MODEL when the environment names one, otherwise the
# role's `model:` under `models:` in config/trelis.yaml, otherwise nothing.
# The harness's judge is not a Trelis role, so its model comes from the
# committed eval/judges specs.
role_model() {
  local name value
  if [ "$1" = judge ]; then
    judge_spec_models
    return
  fi
  name="TRELIS_MODELS_$(printf '%s' "$1" | tr '[:lower:]' '[:upper:]')_MODEL"
  value=${!name:-}
  if [ -n "$value" ]; then
    printf '%s\n' "$value"
  else
    configured_model "$1"
  fi
}

# judge_spec_models prints the distinct judge models the committed Judge Specs
# name, comma-separated; one line of output is the normal case. It asks the
# harness rather than parsing YAML.
judge_spec_models() {
  eval/.venv/bin/python -I -c '
from trelis_eval.judge_specs import default_judge_specs

print(", ".join(sorted({spec.model for spec in default_judge_specs().values()})))
'
}

# configured_model <role> prints models.<role>.model from config/trelis.yaml,
# or nothing. The file is YAML and the harness has no YAML library, so this
# small reader walks only the plain mapping layout the file uses: the
# top-level `models:` block, uncommented role keys, a `model:` under the role.
configured_model() {
  eval/.venv/bin/python - config/trelis.yaml "$1" <<'PY'
import sys

config, role = sys.argv[1], sys.argv[2]
try:
    with open(config, encoding="utf-8") as handle:
        lines = handle.readlines()
except OSError:
    sys.exit(0)
in_models = False
role_indent = None
in_role = False
for raw in lines:
    line = raw.split("#", 1)[0].rstrip()
    stripped = line.strip()
    if not stripped:
        continue
    indent = len(line) - len(line.lstrip())
    key, _, value = stripped.partition(":")
    if indent == 0:
        in_models = key == "models"
        role_indent = None
        in_role = False
    elif in_models:
        if role_indent is None:
            role_indent = indent
        if indent == role_indent:
            in_role = key == role
        elif in_role and key == "model":
            print(value.strip().strip("'\""))
            break
PY
}

# The helpers below read `trelis-eval proxy fixtures --json`, an array of
# {"role": ..., "model": ... or null, "count": ...} entries.

# fixture_count <role> <model> <json> prints the fixtures recorded for one
# role and model, or 0.
fixture_count() {
  jq --arg role "$1" --arg model "$2" \
    '[.[] | select(.role == $role and .model == $model) | .count] | add // 0' <<<"$3"
}

# fixture_word <count> prints "fixture" or "fixtures" for a count.
fixture_word() {
  if [ "$1" -eq 1 ]; then
    printf 'fixture\n'
  else
    printf 'fixtures\n'
  fi
}

# role_fixture_count <role> <json> prints every fixture recorded for a role.
role_fixture_count() {
  jq --arg role "$1" '[.[] | select(.role == $role) | .count] | add // 0' <<<"$2"
}

# role_models <role> <json> prints the models that role's fixtures used,
# comma-separated.
role_models() {
  jq -r --arg role "$1" \
    '[.[] | select(.role == $role) | (.model // "(no model)")] | join(", ")' <<<"$2"
}

# source_models_env exports .local/models.env for `up` and `proxy-restart`: a
# variable already in the environment wins over the file, unlike `make dev`.
# A `bash -e` child does the source because errexit is ignored in a command
# substitution tested by `||`, and a failing line or syntax error must stop
# the import, not half-fill it.
source_models_env() {
  if [ -f .local/models.env ]; then
    local models_env
    models_env=$(
      bash -e -c '
        before=" $(compgen -e | tr "\n" " ") "
        set -a
        . ./.local/models.env
        set +a
        for name in $(compgen -e); do
          case "$before" in
            *" $name "*) continue ;;
          esac
          declare -p "$name" 2>/dev/null || true
        done
      '
    ) || { echo "eval-stack.sh: cannot read .local/models.env" >&2; exit 1; }
    # `declare -p` prints `declare -x NAME=...`; inside this function a plain
    # `declare` would make each variable local and drop it on return, so the
    # import is made global with -g.
    eval "${models_env//declare -/declare -g -}"
  fi
}

# print_fixture_summary prints each routed role's model and recorded fixtures,
# after computing `fixtures_json`.
print_fixture_summary() {
  local routed_roles=(embedding) role model total noun count recorded
  if [ "$rerank" = true ]; then routed_roles+=(rerank); fi
  if [ "$chat" = true ]; then routed_roles+=(chat); fi
  if [ "$judge" = true ]; then routed_roles+=(judge); fi
  echo "model and recorded fixtures per routed role:" >&2
  for role in "${routed_roles[@]}"; do
    model=$(role_model "$role")
    total=$(role_fixture_count "$role" "$fixtures_json")
    noun=$(fixture_word "$total")
    if [ -z "$model" ]; then
      echo "  $role: model: unknown; $total $noun recorded under this role" >&2
      continue
    fi
    count=$(fixture_count "$role" "$model" "$fixtures_json")
    echo "  $role: model $model; $count $(fixture_word "$count") recorded for it" >&2
    if [ "$count" -eq 0 ] && [ "$total" -gt 0 ]; then
      recorded=$(role_models "$role" "$fixtures_json")
      if [ "$mode" = replay ]; then
        echo "eval-stack.sh: warning: $role has $total $noun but none for model $model; every $role call will fail as a missing fixture (recorded models: $recorded)" >&2
      else
        echo "eval-stack.sh: warning: $role has $total $noun but none for model $model; every $role call will be paid (recorded models: $recorded)" >&2
      fi
    fi
  done
}

# check_forwarding validates the provider keys and URLs a record or
# passthrough run needs. Replay needs no provider at all.
check_forwarding() {
  if [ "$mode" = record ] || [ "$mode" = passthrough ]; then
    if [ -z "${TRELIS_MODELS_EMBEDDING_API_KEY:-}" ]; then
      echo "eval-stack.sh: $mode mode needs TRELIS_MODELS_EMBEDDING_API_KEY for the upstream provider" >&2
      exit 1
    fi
    if [ "$rerank" = true ] && [ -z "${TRELIS_MODELS_RERANK_API_KEY:-}" ]; then
      echo "eval-stack.sh: $mode mode with --rerank needs TRELIS_MODELS_RERANK_API_KEY for the upstream provider" >&2
      exit 1
    fi
    if [ "$chat" = true ]; then
      if [ -z "$chat_upstream" ]; then
        echo "eval-stack.sh: $mode mode with --chat needs the chat provider in EVAL_CHAT_UPSTREAM or TRELIS_MODELS_CHAT_BASE_URL" >&2
        exit 1
      fi
      case "$chat_upstream" in
        "http://$proxy_addr"*) echo "eval-stack.sh: the chat upstream $chat_upstream is the proxy itself; set EVAL_CHAT_UPSTREAM to the provider" >&2; exit 1 ;;
      esac
      if [ -z "${TRELIS_MODELS_CHAT_API_KEY:-}" ]; then
        echo "eval-stack.sh: $mode mode with --chat needs TRELIS_MODELS_CHAT_API_KEY for the upstream provider" >&2
        exit 1
      fi
    fi
    if [ "$judge" = true ]; then
      if [ -z "$judge_upstream" ]; then
        echo "eval-stack.sh: $mode mode with --judge needs the judge provider in EVAL_JUDGE_UPSTREAM or TRELIS_EVAL_JUDGE_BASE_URL (export .local/eval.env first)" >&2
        exit 1
      fi
      case "$judge_upstream" in
        "http://$proxy_addr"*) echo "eval-stack.sh: the judge upstream $judge_upstream is the proxy itself; set EVAL_JUDGE_UPSTREAM to the provider" >&2; exit 1 ;;
      esac
    fi
  fi
  if [ "$rerank" = false ]; then
    if [ -n "${TRELIS_MODELS_RERANK_BASE_URL:-}" ] || grep -Eq '^[[:space:]]+rerank:' config/trelis.yaml; then
      echo "eval-stack.sh: warning: rerank is configured but not routed through the proxy, so rerank calls reach the provider unrecorded; pass --rerank" >&2
    fi
  fi
  if [ "$chat" = false ]; then
    if [ -n "${TRELIS_MODELS_CHAT_BASE_URL:-}" ] || grep -Eq '^[[:space:]]+chat:' config/trelis.yaml; then
      echo "eval-stack.sh: warning: chat is configured but not routed through the proxy, so answer and query-rewrite calls reach the provider unrecorded and every re-run pays for them; pass --chat" >&2
    fi
  fi
}

# start_proxy starts the proxy in the parsed mode and roles, waiting for it to
# bind. The proxy forwards in record and passthrough modes; replay reads only
# fixtures.
start_proxy() {
  local proxy_args=(proxy --mode "$mode" --fixtures "$fixtures" --listen "$proxy_addr"
    --usage-log "$usage_log")
  if [ "$mode" != replay ]; then
    proxy_args+=(--upstream "embedding=$upstream")
    if [ "$rerank" = true ]; then
      proxy_args+=(--upstream "rerank=$rerank_upstream")
    fi
    if [ "$chat" = true ]; then
      proxy_args+=(--upstream "chat=$chat_upstream")
    fi
    if [ "$judge" = true ]; then
      proxy_args+=(--upstream "judge=$judge_upstream")
    fi
  fi
  nohup eval/.venv/bin/trelis-eval "${proxy_args[@]}" > "$state/proxy.log" 2>&1 &
  echo $! > "$state/proxy.pid"
  # Any HTTP answer (a GET is a 405) means the proxy has bound its port.
  wait_for 20 "the proxy on $proxy_addr" curl -s -o /dev/null -m 2 "http://$proxy_addr/"
  alive proxy || report_dead proxy
}

cmd=${1:-}
case "$cmd" in
  up)
    [ $# -ge 2 ] || usage
    mode=$2
    rerank=false
    chat=false
    judge=false
    case "$mode" in record|replay|passthrough) ;; *) usage ;; esac
    shift 2
    for flag in "$@"; do
      case "$flag" in
        --rerank) rerank=true ;;
        --chat) chat=true ;;
        --judge) judge=true ;;
        *) usage ;;
      esac
    done
    source_models_env
    if alive proxy || alive trelis; then
      echo "eval-stack.sh: already running; run \`scripts/eval-stack.sh down\` first" >&2; exit 1
    fi
    if curl -fsS -m 2 "$trelis_url/healthz" >/dev/null 2>&1; then
      echo "eval-stack.sh: something already serves $trelis_url (make dev?); stop it first" >&2; exit 1
    fi
    if curl -s -o /dev/null -m 2 "http://$proxy_addr/"; then
      echo "eval-stack.sh: something already serves http://$proxy_addr; stop it first" >&2; exit 1
    fi
    # The chat role's and the harness judge's real providers are read before
    # the proxy URLs replace them. A base URL that already points at the proxy
    # (left exported by an earlier `up`) would make the proxy call itself.
    chat_upstream=${EVAL_CHAT_UPSTREAM:-${TRELIS_MODELS_CHAT_BASE_URL:-}}
    judge_upstream=${EVAL_JUDGE_UPSTREAM:-${TRELIS_EVAL_JUDGE_BASE_URL:-}}
    check_forwarding
    mkdir -p "$state" "$fixtures"

    uv sync --project eval -q
    if ! command -v jq >/dev/null 2>&1; then
      echo "eval-stack.sh: jq is required to read the fixture summary" >&2
      exit 1
    fi

    # What a paid run is about to send. The model travels in every request, so
    # a changed one misses every recorded fixture and a record run pays again:
    # show each routed role's model and the fixtures already answering it.
    # A broken fixture tree stops here with the harness's one-line error,
    # before the proxy or Trelis starts.
    fixtures_json=$(eval/.venv/bin/trelis-eval proxy fixtures --json --fixtures "$fixtures") || exit 1
    print_fixture_summary

    # The harness refuses a server whose Chunk sizes are estimated, so the
    # stack's Trelis links the pinned tokenizer. Both files come from the
    # same fetch script the Makefile calls.
    scripts/fetch-tokenizer.sh >/dev/null
    tokenizer_lib=$(scripts/fetch-tokenizer.sh --print-lib-dir)
    CGO_ENABLED=1 CGO_LDFLAGS="-L$tokenizer_lib" \
      go build -tags hftokenizers \
      -ldflags "-X github.com/phongnd2802/trelis/internal/buildinfo.Revision=$(scripts/revision.sh)" \
      -o "$state/trelis" ./cmd/server

    start_proxy

    export TRELIS_MODELS_EMBEDDING_BASE_URL="http://$proxy_addr/embedding"
    if [ "$rerank" = true ]; then
      export TRELIS_MODELS_RERANK_BASE_URL="http://$proxy_addr/rerank"
    fi
    if [ "$chat" = true ]; then
      export TRELIS_MODELS_CHAT_BASE_URL="http://$proxy_addr/chat"
    fi
    nohup "$state/trelis" -config config/trelis.yaml > "$state/trelis.log" 2>&1 &
    echo $! > "$state/trelis.pid"
    wait_for 90 "Trelis at $trelis_url/readyz" curl -fsS -m 2 "$trelis_url/readyz"

    routes="embedding via http://$proxy_addr/embedding"
    if [ "$rerank" = true ]; then
      routes="$routes, rerank via http://$proxy_addr/rerank"
    fi
    if [ "$chat" = true ]; then
      routes="$routes, chat via http://$proxy_addr/chat"
    fi
    cat >&2 <<EOF
eval stack up ($mode): Trelis $trelis_url, $routes
fixtures: $fixtures ($(find "$fixtures" -type f -name '*.json' | wc -l) recorded)
usage: $usage_log
for trelis-eval runs: export TRELIS_EVAL_MODEL_MODE=$mode
logs: $state/trelis.log, $state/proxy.log; stop with scripts/eval-stack.sh down
EOF
    if [ "$judge" = true ]; then
      # The judge is the harness's model, not a Trelis role, so the shell that
      # runs trelis-eval points it at the proxy.
      echo "for the harness's judge: export TRELIS_EVAL_JUDGE_BASE_URL=http://$proxy_addr/judge" >&2
    fi
    ;;
  proxy-restart)
    [ $# -ge 2 ] || usage
    mode=$2
    rerank=false
    chat=false
    judge=false
    case "$mode" in record|replay|passthrough) ;; *) usage ;; esac
    shift 2
    for flag in "$@"; do
      case "$flag" in
        --rerank) rerank=true ;;
        --chat) chat=true ;;
        --judge) judge=true ;;
        *) usage ;;
      esac
    done
    if ! alive trelis; then
      echo "eval-stack.sh: proxy-restart needs Trelis up; run \`scripts/eval-stack.sh up\` first" >&2; exit 1
    fi
    source_models_env
    chat_upstream=${EVAL_CHAT_UPSTREAM:-${TRELIS_MODELS_CHAT_BASE_URL:-}}
    judge_upstream=${EVAL_JUDGE_UPSTREAM:-${TRELIS_EVAL_JUDGE_BASE_URL:-}}
    check_forwarding
    mkdir -p "$state" "$fixtures"
    uv sync --project eval -q
    if ! command -v jq >/dev/null 2>&1; then
      echo "eval-stack.sh: jq is required to read the fixture summary" >&2
      exit 1
    fi
    fixtures_json=$(eval/.venv/bin/trelis-eval proxy fixtures --json --fixtures "$fixtures") || exit 1
    print_fixture_summary
    stop proxy
    start_proxy
    echo "proxy restarted in $mode on $proxy_addr; Trelis stays up at $trelis_url" >&2
    if [ "$judge" = true ]; then
      echo "for the harness's judge: export TRELIS_EVAL_JUDGE_BASE_URL=http://$proxy_addr/judge" >&2
    fi
    ;;
  down)
    [ $# -eq 1 ] || usage
    stop trelis
    stop proxy
    ;;
  status)
    [ $# -eq 1 ] || usage
    for name in proxy trelis; do
      if alive "$name"; then echo "$name: running ($(cat "$state/$name.pid"))"; else echo "$name: stopped"; fi
    done
    ;;
  *) usage ;;
esac
