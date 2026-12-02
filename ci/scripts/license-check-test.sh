#!/usr/bin/env bash
#
# Copyright IBM Corp. All Rights Reserved.
#
# SPDX-License-Identifier: Apache-2.0
#

# Tests ci/scripts/license-check.sh offline, with fixture SBOMs. Run from the repository root:
# `make license-policy-check-test`.

set -uo pipefail

check=./ci/scripts/license-check.sh
real_policy=docs/development/license-policy.json
failures=0
pass() { echo "PASS: $1"; }
fail() { echo "FAIL: $1" >&2; failures=$((failures + 1)); }

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

cat >"$tmp/policy.json" <<'JSON'
{
  "allowed": ["Apache-2.0", "MIT"],
  "reviewRequired": ["MPL-2.0"],
  "denied": ["GPL-3.0-only", "CC-BY-SA-4.0"],
  "ignoreModulePrefixes": ["example.com/self"],
  "warnOnlySbomModules": ["example.com/self/integration"],
  "dispositions": [
    {"module": "example.com/undetected", "reason": "LICENSE is MIT."},
    {"module": "example.com/pinned", "version": "v1.0.0", "reason": "LICENSE is MIT."},
    {"module": "example.com/docs-license", "reason": "Code is Apache-2.0; docs are CC-BY-SA-4.0."}
  ]
}
JSON

# sbom FILE MODULE NAME VERSION LICENSE-JSON: write an SBOM with one component. LICENSE-JSON is the
# value of the component's licenses field, or "null".
sbom() {
  jq -n --arg mod "$2" --arg n "$3" --arg v "$4" --argjson l "$5" \
    '{bomFormat: "CycloneDX", metadata: {component: {name: $mod}},
      components: [{name: $n, version: $v, licenses: $l}]}' >"$1"
}
id() { printf '[{"license":{"id":"%s"}}]' "$1"; }
expr() { printf '[{"expression":"%s"}]' "$1"; }

# expect WANT NAME MODULE DEP VERSION LICENSE-JSON [POLICY]: WANT is pass, fail or warn.
expect() {
  local want="$1" name="$2" mod="$3" dep="$4" ver="$5" lic="$6" pol="${7:-$tmp/policy.json}" out rc
  rm -rf "$tmp/s" && mkdir "$tmp/s"
  sbom "$tmp/s/a.cdx.json" "$mod" "$dep" "$ver" "$lic"
  out="$("$check" -p "$pol" "$tmp/s" 2>&1)"
  rc=$?
  case $want in
    pass) [ "$rc" -eq 0 ] && ! grep -qE '^(FAIL|WARN)' <<<"$out" && pass "$name" || fail "$name: rc=$rc out=$out" ;;
    fail) [ "$rc" -eq 1 ] && grep -q '^FAIL' <<<"$out" && pass "$name" || fail "$name: rc=$rc out=$out" ;;
    warn) [ "$rc" -eq 0 ] && grep -q '^WARN' <<<"$out" && pass "$name" || fail "$name: rc=$rc out=$out" ;;
  esac
}

S=example.com/self
expect pass "allowed license" $S example.com/a v1.0.0 "$(id MIT)"
expect fail "denied license" $S example.com/a v1.0.0 "$(id GPL-3.0-only)"
expect fail "review-required license without disposition" $S example.com/a v1.0.0 "$(id MPL-2.0)"
expect fail "license outside the policy" $S example.com/a v1.0.0 "$(id Foo-1.0)"
expect fail "undetected license without disposition (null)" $S example.com/a v1.0.0 null
expect fail "undetected license without disposition (empty)" $S example.com/a v1.0.0 '[]'
expect pass "undetected license with disposition" $S example.com/undetected v1.0.0 null
expect pass "disposition pinned to the version" $S example.com/pinned v1.0.0 null
expect fail "disposition pinned to another version" $S example.com/pinned v1.1.0 null
expect pass "review-required license with disposition" $S example.com/undetected v1.0.0 "$(id MPL-2.0)"
expect pass "OR with one allowed option" $S example.com/a v1.0.0 "$(expr 'GPL-3.0-only OR MIT')"
expect fail "OR with no allowed option" $S example.com/a v1.0.0 "$(expr 'GPL-3.0-only OR MPL-2.0')"
expect pass "AND with all allowed" $S example.com/a v1.0.0 "$(expr 'MIT AND Apache-2.0')"
expect fail "AND with a denied part" $S example.com/a v1.0.0 "$(expr 'MIT AND GPL-3.0-only')"
expect pass "parentheses: AND binds inside" $S example.com/a v1.0.0 "$(expr 'MIT AND (GPL-3.0-only OR Apache-2.0)')"
expect fail "parentheses: AND with a failing group" $S example.com/a v1.0.0 "$(expr '(MIT OR Apache-2.0) AND (GPL-3.0-only OR MPL-2.0)')"
expect pass "AND binds tighter than OR" $S example.com/a v1.0.0 "$(expr 'GPL-3.0-only AND MPL-2.0 OR MIT')"
expect fail "several license entries all count (AND)" $S example.com/a v1.0.0 '[{"license":{"id":"MIT"}},{"license":{"id":"GPL-3.0-only"}}]'
expect pass "in-repo module is ignored" $S example.com/self/x v0.0.0 null
expect pass "go-digest has a disposition" $S github.com/opencontainers/go-digest v1.0.0 "$(id CC-BY-SA-4.0)" "$real_policy"
expect fail "go-digest without the disposition" $S github.com/opencontainers/go-digest v1.0.0 "$(id CC-BY-SA-4.0)"
expect warn "integration module only warns" example.com/self/integration example.com/a v1.0.0 "$(id GPL-3.0-only)"

# A license recorded as evidence (cyclonedx-gomod's usual form) counts like a declared one.
rm -rf "$tmp/s" && mkdir "$tmp/s"
sbom "$tmp/s/a.cdx.json" $S example.com/a v1.0.0 null
jq '.components[0].evidence = {licenses: [{license: {id: "MIT"}}]}' "$tmp/s/a.cdx.json" >"$tmp/s/b.cdx.json" && rm "$tmp/s/a.cdx.json"
rc=0; "$check" -p "$tmp/policy.json" "$tmp/s" >/dev/null 2>&1 || rc=$?
[ "$rc" -eq 0 ] && pass "evidence license" || fail "evidence license: rc=$rc"

# Usage and policy errors exit 2.
rc=0; "$check" >/dev/null 2>&1 || rc=$?
[ "$rc" -eq 2 ] && pass "no argument exits 2" || fail "no argument: rc=$rc"
jq '.dispositions += [{"module": "example.com/x", "reason": " "}]' "$tmp/policy.json" >"$tmp/bad.json"
rc=0; "$check" -p "$tmp/bad.json" "$tmp/s" >/dev/null 2>&1 || rc=$?
[ "$rc" -eq 2 ] && pass "disposition without a reason exits 2" || fail "empty reason: rc=$rc"
jq '.denied += ["MIT"]' "$tmp/policy.json" >"$tmp/bad.json"
rc=0; "$check" -p "$tmp/bad.json" "$tmp/s" >/dev/null 2>&1 || rc=$?
[ "$rc" -eq 2 ] && pass "an id in two lists exits 2" || fail "duplicate id: rc=$rc"

# The committed policy must be valid.
rm -rf "$tmp/s" && mkdir "$tmp/s" && sbom "$tmp/s/a.cdx.json" x y v1 "$(id MIT)"
rc=0; "$check" -p "$real_policy" "$tmp/s" >/dev/null 2>&1 || rc=$?
[ "$rc" -eq 0 ] && pass "committed policy is valid" || fail "committed policy: rc=$rc"

if [ "$failures" -gt 0 ]; then
  echo "$failures failure(s)" >&2
  exit 1
fi
echo "All tests passed."
