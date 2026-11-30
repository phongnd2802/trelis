#!/usr/bin/env bash
# Check the feature map: docs/feature-map.md (the index) and one file per
# area under docs/features/.
#
# - Every repo path an area file or the index names in backticks exists. A
#   backticked token counts as a path when its first segment is a tracked
#   top-level file or directory (internal/, cmd/, migrations/, compose.yaml...);
#   routes (/documents), config keys (server.swagger) and commands are left
#   alone.
# - Every relative Markdown link in them resolves to a file, so the index and
#   the cross-area links keep working when a file is renamed.
# - Every area file is listed in the index.
#
# Run from the repo root (make lint does).
#
# Usage: scripts/check-feature-map.sh
set -euo pipefail

index=docs/feature-map.md
files=("$index" docs/features/*.md)
top=$(git ls-files | cut -d/ -f1 | sort -u)

status=0
for file in "${files[@]}"; do
  while read -r token; do
    first=${token%%/*}
    grep -qxF -- "$first" <<<"$top" || continue
    if [ ! -e "$token" ]; then
      echo "check-feature-map: $file names $token, which does not exist" >&2
      status=1
    fi
  done < <(grep -oE '`[^` ]+`' "$file" | tr -d '`' | sort -u)

  dir=$(dirname "$file")
  while read -r link; do
    target=${link%%#*}
    [ -n "$target" ] || continue
    case $target in http://* | https://* | mailto:*) continue ;; esac
    if [ ! -e "$dir/$target" ]; then
      echo "check-feature-map: $file links to $link, which does not exist" >&2
      status=1
    fi
  done < <(grep -oE '\]\([^)]+\)' "$file" | sed -E 's/^\]\((.*)\)$/\1/' | sort -u)
done

for area in docs/features/*.md; do
  if ! grep -qF "](features/$(basename "$area"))" "$index"; then
    echo "check-feature-map: $index does not link to $area" >&2
    status=1
  fi
done
exit $status
