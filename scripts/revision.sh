#!/usr/bin/env bash
# Print the revision of this checkout: the short HEAD hash with "-dirty"
# appended while a tracked file differs from it, or "unknown" outside a git
# checkout. It is the one place the revision is read from: the Makefile, the
# Docker build arg and CI all call it.
set -uo pipefail

revision=$(git rev-parse --short HEAD 2>/dev/null) || {
  echo unknown
  exit 0
}
if [ -n "$(git status --porcelain --untracked-files=no)" ]; then
  revision+="-dirty"
fi
echo "$revision"
