#!/usr/bin/env bash
#
# Copyright IBM Corp. All Rights Reserved.
#
# SPDX-License-Identifier: Apache-2.0
#

# Tests ci/scripts/module-graph-check.sh offline. Run from the repository root:
# `make module-graph-check-test`.

set -uo pipefail

check="$PWD/ci/scripts/module-graph-check.sh"
failures=0
pass() { echo "PASS: $1"; }
fail() { echo "FAIL: $1" >&2; failures=$((failures + 1)); }

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
# No network and an empty cache: a require that is not in the cache cannot resolve.
export GOPROXY=off GOFLAGS=-mod=mod GOMODCACHE="$tmp/cache"

mkdir "$tmp/ok" "$tmp/bad"
printf 'module example.com/ok\n\ngo 1.21\n' >"$tmp/ok/go.mod"
printf 'module example.com/bad\n\ngo 1.21\n\nrequire example.com/missing v0.0.0\n' >"$tmp/bad/go.mod"

if out="$("$check" "$tmp/ok" 2>&1)"; then pass "accepts a module that resolves"; else fail "ok: $out"; fi
if out="$("$check" "$tmp/bad" 2>&1)"; then
  fail "bad module accepted: $out"
elif grep -qF "does not resolve" <<<"$out"; then
  pass "rejects a module that does not resolve"
else
  fail "bad: no message: $out"
fi
if out="$("$check" "$tmp/ok" "$tmp/bad" 2>&1)"; then fail "mixed list accepted"; else pass "fails when any module fails"; fi

[ "$failures" -eq 0 ]
