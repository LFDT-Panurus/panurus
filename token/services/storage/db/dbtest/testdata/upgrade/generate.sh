#!/usr/bin/env bash
#
# Copyright IBM Corp. All Rights Reserved.
#
# SPDX-License-Identifier: Apache-2.0
#
# Regenerates schema.sql and db.sqlite of the release directories that hold a data.sql.
#
#   ./generate.sh v0.21.0 v0.29.0
#
# schema.sql is what the stores of the release ran to create their tables: dumpschema.go runs in a
# checkout of the release tag, since it uses the API of that release. data.sql is written by hand.
# The checkouts need the modules of the release in the Go module cache, or the network.
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
work="$(mktemp -d)"
trap 'git worktree remove --force "$work/src" 2>/dev/null || true; rm -rf "$work"' EXIT

for release in "$@"; do
  git worktree add --detach "$work/src" "$release"
  mkdir -p "$work/src/zz_gen" "$work/out"
  cp "$here/dumpschema.go" "$work/src/zz_gen/main.go"
  sed -i.bak '/^\/\/go:build ignore$/d' "$work/src/zz_gen/main.go"
  (cd "$work/src" && go run ./zz_gen "$work/out")
  # The last statement of a store's script may lack its semicolon.
  : >"$here/$release/schema.sql"
  for script in "$work"/out/0[1-8]-*.sql; do
    { cat "$script"; printf ';\n'; } >>"$here/$release/schema.sql"
  done
  git worktree remove --force "$work/src"
  rm -rf "$work/out"
done

(cd "$here" && go run generate.go "$@")
