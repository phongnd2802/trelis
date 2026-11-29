#!/usr/bin/env bash
# Create a versioned adversarial access set's Principals, Groups and membership
# through the admin CLI, then issue one fresh API key per Principal.
#
# The set's access.toml is the only input. Everything here is idempotent: a
# Principal, Group or membership that already exists is kept, each Principal's
# operator flag is set from the file, and each set Principal's membership in the
# set's Groups is converged: a set Principal the file does not list in a set
# Group is removed. (Trelis has no Group-member listing route, so the script
# learns this from GET /me with the Principal's own key.) The keys are written
# to .local/eval-access.env and never printed; export that file before
# `trelis-eval adversarial setup`.
#
# Usage:
#   scripts/eval-access-setup.sh --set DIR [--env-out FILE] [--dry-run]
#
# Environment:
#   TRELIS_BIN       the admin CLI executable (default: bin/trelis when built,
#                    otherwise `go run ./cmd/server`; split on spaces)
#   TRELIS_CONFIG    the config the CLI loads (default: config/trelis.yaml)
#   TRELIS_BASE_URL  the running Trelis that GET /me reads (default:
#                    http://localhost:8080); membership convergence needs it
#   PYTHON           the Python 3.11+ interpreter used to read access.toml
#                    (default: python3)
#
# `--dry-run` prints the `trelis admin` commands it would run and writes
# nothing, so it can be checked without a database, a server or an admin CLI.
set -euo pipefail

usage() {
  sed -n '/^# Usage:/,/^#$/p' "$0" | sed -e '$d' -e 's/^# \{0,1\}//' >&2
  exit 64
}

root=$(git rev-parse --show-toplevel)
cd "$root"

set_dir=
env_out=.local/eval-access.env
dry_run=false
while [ $# -gt 0 ]; do
  case "$1" in
    --set)
      [ $# -ge 2 ] || usage
      set_dir=$2
      shift 2
      ;;
    --env-out)
      [ $# -ge 2 ] || usage
      env_out=$2
      shift 2
      ;;
    --dry-run)
      dry_run=true
      shift
      ;;
    -h|--help)
      sed -n '/^# Usage:/,/^#$/p' "$0" | sed -e '$d' -e 's/^# \{0,1\}//'
      exit 0
      ;;
    *) usage ;;
  esac
done
[ -n "$set_dir" ] || usage

python=${PYTHON:-python3}
command -v "$python" >/dev/null 2>&1 || {
  echo "eval-access-setup.sh: $python is not on PATH" >&2
  exit 1
}
plan=$(
  PYTHONPATH="$root/eval/src${PYTHONPATH:+:$PYTHONPATH}" "$python" - "$set_dir" <<'PY'
import sys

from trelis_eval.access import load_access_set, principal_key_env

try:
    access = load_access_set(sys.argv[1])
except ValueError as exc:
    raise SystemExit(f"eval-access-setup.sh: {exc}")

for principal in access.principals:
    print(
        "P",
        principal.name,
        "1" if principal.operator else "0",
        principal_key_env(principal.name),
        sep="\t",
    )
for group in access.groups:
    print("G", group.name, sep="\t")
    for member in group.members:
        print("M", group.name, member, sep="\t")
PY
) || exit 1

if [ -n "${TRELIS_BIN:-}" ]; then
  read -r -a trelis_cmd <<<"$TRELIS_BIN"
elif [ -x bin/trelis ]; then
  trelis_cmd=(bin/trelis)
else
  trelis_cmd=(go run ./cmd/server)
fi
admin=("${trelis_cmd[@]}" -config "${TRELIS_CONFIG:-config/trelis.yaml}" admin)

print_admin() {
  printf '%q' "${admin[0]}"
  local word
  for word in "${admin[@]:1}" "$@"; do
    printf ' %q' "$word"
  done
  printf '\n'
}

if [ "$dry_run" = true ]; then
  principals=0
  while IFS=$'\t' read -r kind name operator env_name; do
    [ "$kind" = P ] || continue
    if [ "$operator" = 1 ]; then
      print_admin principal create --operator "$name"
      print_admin principal set-operator "$name" --on
    else
      print_admin principal create "$name"
      print_admin principal set-operator "$name" --off
    fi
    principals=$((principals + 1))
  done <<<"$plan"
  while IFS=$'\t' read -r kind name _; do
    [ "$kind" = G ] || continue
    print_admin group create "$name"
  done <<<"$plan"
  while IFS=$'\t' read -r kind group principal _; do
    [ "$kind" = M ] || continue
    print_admin group add-member "$group" "$principal"
  done <<<"$plan"
  while IFS=$'\t' read -r kind name _ env_name; do
    [ "$kind" = P ] || continue
    print_admin key create "$name"
    printf '# TRELIS_EVAL_KEY_%s -> %s\n' "$env_name" "$env_out"
  done <<<"$plan"
  printf '# would GET %s/me for each Principal and remove unlisted membership\n' \
    "${TRELIS_BASE_URL:-http://localhost:8080}"
  printf '# dry run: wrote nothing for %s Principal(s)\n' "$principals"
  exit 0
fi

tmp_dir=$(mktemp -d)
tmp_env=
trap 'rm -rf "$tmp_dir"; if [ -n "${tmp_env:-}" ]; then rm -f "$tmp_env"; fi' EXIT

# run_admin captures the CLI's stdout and stderr; a caller may ignore only the
# already-exists answer, which is what makes a re-run idempotent.
run_admin() {
  "${admin[@]}" "$@" >"$tmp_dir/out" 2>"$tmp_dir/err"
}

already_exists() {
  grep -q 'already exists' "$tmp_dir/err"
}

fail_with_stderr() {
  cat "$tmp_dir/err" >&2
  exit 1
}

principals=()
keys_file="$tmp_dir/keys.tsv"
: >"$keys_file"
chmod 600 "$keys_file"

# Keys come before membership convergence: GET /me, called with each key, is
# how the script learns which of the set's Groups that Principal is still in.
while IFS=$'\t' read -r kind name operator env_name; do
  [ "$kind" = P ] || continue
  principals+=("$name")
  if [ "$operator" = 1 ]; then
    create=(--operator)
    state=--on
  else
    create=()
    state=--off
  fi
  if ! run_admin principal create "${create[@]}" "$name"; then
    already_exists || fail_with_stderr
  fi
  run_admin principal set-operator "$name" "$state" || fail_with_stderr
  run_admin key create "$name" || fail_with_stderr
  output=$(cat "$tmp_dir/out")
  key=${output#*$'\t'}
  if [ "$key" = "$output" ] || [ -z "$key" ]; then
    echo "eval-access-setup.sh: key create for $name did not print <id><TAB><key>" >&2
    exit 1
  fi
  printf '%s\t%s\t%s\n' "$name" "$env_name" "$key" >>"$keys_file"
done <<<"$plan"

while IFS=$'\t' read -r kind name _; do
  [ "$kind" = G ] || continue
  if ! run_admin group create "$name"; then
    already_exists || fail_with_stderr
  fi
done <<<"$plan"

while IFS=$'\t' read -r kind group principal _; do
  [ "$kind" = M ] || continue
  if ! run_admin group add-member "$group" "$principal"; then
    already_exists || fail_with_stderr
  fi
done <<<"$plan"

key_for() {
  awk -F '\t' -v name="$1" '$1 == name { print $3; found = 1 } END { exit !found }' "$keys_file"
}

group_declared() {
  awk -F '\t' -v group="$1" '$1 == "G" && $2 == group { found = 1 } END { exit !found }' <<<"$plan"
}

member_declared() {
  awk -F '\t' -v group="$1" -v principal="$2" \
    '$1 == "M" && $2 == group && $3 == principal { found = 1 } END { exit !found }' <<<"$plan"
}

base_url=${TRELIS_BASE_URL:-http://localhost:8080}
while IFS=$'\t' read -r kind name _ _; do
  [ "$kind" = P ] || continue
  key=$(key_for "$name") || {
    echo "eval-access-setup.sh: no key recorded for $name" >&2
    exit 1
  }
  if ! current_groups=$(
    TRELIS_EVAL_KEY="$key" TRELIS_BASE_URL="$base_url" "$python" - "$name" <<'PY'
import json
import os
import sys
import urllib.request

url = os.environ["TRELIS_BASE_URL"].rstrip("/") + "/me"
request = urllib.request.Request(
    url, headers={"Authorization": f"Bearer {os.environ['TRELIS_EVAL_KEY']}"}
)
try:
    with urllib.request.urlopen(request, timeout=10) as response:
        principal = json.load(response)
except (OSError, ValueError) as exc:
    raise SystemExit(f"eval-access-setup.sh: GET {url} for {sys.argv[1]} failed: {exc}")
for group in principal.get("groups") or []:
    name = group.get("name")
    if name:
        print(name)
PY
  ); then
    echo "eval-access-setup.sh: cannot read $name's Groups from $base_url" >&2
    exit 1
  fi
  while IFS= read -r group; do
    [ -n "$group" ] || continue
    group_declared "$group" || continue
    if ! member_declared "$group" "$name"; then
      if ! run_admin group remove-member "$group" "$name"; then
        echo "eval-access-setup.sh: cannot remove $name from $group" >&2
        cat "$tmp_dir/err" >&2
        exit 1
      fi
    fi
  done <<<"$current_groups"
done <<<"$plan"

mkdir -p "$(dirname "$env_out")"
umask 077
tmp_env=$(mktemp "$(dirname "$env_out")/.eval-access.XXXXXX")
{
  printf '# Generated by scripts/eval-access-setup.sh from %s; do not commit.\n' "$set_dir"
  while IFS=$'\t' read -r kind name _ env_name; do
    [ "$kind" = P ] || continue
    key=$(key_for "$name") || {
      echo "eval-access-setup.sh: no key recorded for $name" >&2
      rm -f "$tmp_env"
      exit 1
    }
    printf 'TRELIS_EVAL_KEY_%s=%q\n' "$env_name" "$key"
  done <<<"$plan"
} >"$tmp_env"
mv "$tmp_env" "$env_out"
chmod 600 "$env_out"
printf 'Wrote %s API key(s) to %s\n' "${#principals[@]}" "$env_out"
printf 'Source it with: set -a; . %q; set +a\n' "$env_out"