#!/usr/bin/env bash
#
# Copyright IBM Corp. All Rights Reserved.
#
# SPDX-License-Identifier: Apache-2.0
#

# Checks that the module graph resolves in each module directory given as an argument. With no
# argument, it checks every tracked go.mod. `go list -m all` can exit 0 when it cannot resolve a
# module, so any output on stderr is a failure. Run from the repository root:
# `make module-graph-check`.

set -uo pipefail

if [ "$#" -gt 0 ]; then
  dirs=("$@")
else
  dirs=()
  while IFS= read -r d; do dirs+=("$d"); done < <(git ls-files '*go.mod' | xargs -n1 dirname | sort)
  if [ "${#dirs[@]}" -eq 0 ]; then
    echo "no tracked go.mod found" >&2
    exit 1
  fi
fi

failed=0
for dir in "${dirs[@]}"; do
  echo "  Checking module: $dir"
  if ! err="$(cd "$dir" && go list -mod=readonly -m all 2>&1 >/dev/null)" || [ -n "$err" ]; then
    echo "module graph of $dir does not resolve:" >&2
    echo "$err" >&2
    failed=1
  fi
done
exit "$failed"
