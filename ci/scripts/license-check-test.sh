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
# verdict STATUS NAME DETAIL: pass when STATUS is 0, else fail with DETAIL.
verdict() { if [ "$1" -eq 0 ]; then pass "$2"; else fail "$2: $3"; fi; }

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
    {"module": "example.com/undetected", "licenses": ["UNDETECTED", "MPL-2.0"], "reason": "LICENSE is MIT."},
    {"module": "example.com/pinned", "version": "v1.0.0", "licenses": ["UNDETECTED"], "reviewed": "2026-01-31", "reason": "LICENSE is MIT."},
    {"module": "example.com/docs-license", "licenses": ["CC-BY-SA-4.0"], "reason": "Code is Apache-2.0; docs are CC-BY-SA-4.0."}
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
lexpr() { printf '[{"expression":"%s"}]' "$1"; }

# expect WANT NAME MODULE DEP VERSION LICENSE-JSON [POLICY]: WANT is pass, fail or warn.
expect() {
  local want="$1" name="$2" mod="$3" dep="$4" ver="$5" lic="$6" pol="${7:-$tmp/policy.json}" out rc
  rm -rf "$tmp/s" && mkdir "$tmp/s"
  sbom "$tmp/s/a.cdx.json" "$mod" "$dep" "$ver" "$lic"
  out="$("$check" -p "$pol" "$tmp/s" 2>&1)"
  rc=$?
  local ok=1
  case $want in
    pass) if [ "$rc" -eq 0 ] && ! grep -qE '^(FAIL|WARN)' <<<"$out"; then ok=0; fi ;;
    fail) if [ "$rc" -eq 1 ] && grep -q '^FAIL' <<<"$out"; then ok=0; fi ;;
    warn) if [ "$rc" -eq 0 ] && grep -q '^WARN' <<<"$out"; then ok=0; fi ;;
  esac
  verdict "$ok" "$name" "rc=$rc out=$out"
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
expect pass "OR with one allowed option" $S example.com/a v1.0.0 "$(lexpr 'GPL-3.0-only OR MIT')"
expect fail "OR with no allowed option" $S example.com/a v1.0.0 "$(lexpr 'GPL-3.0-only OR MPL-2.0')"
expect pass "AND with all allowed" $S example.com/a v1.0.0 "$(lexpr 'MIT AND Apache-2.0')"
expect fail "AND with a denied part" $S example.com/a v1.0.0 "$(lexpr 'MIT AND GPL-3.0-only')"
expect pass "parentheses: AND binds inside" $S example.com/a v1.0.0 "$(lexpr 'MIT AND (GPL-3.0-only OR Apache-2.0)')"
expect fail "parentheses: AND with a failing group" $S example.com/a v1.0.0 "$(lexpr '(MIT OR Apache-2.0) AND (GPL-3.0-only OR MPL-2.0)')"
expect pass "AND binds tighter than OR" $S example.com/a v1.0.0 "$(lexpr 'GPL-3.0-only AND MPL-2.0 OR MIT')"
expect fail "several license entries all count (AND)" $S example.com/a v1.0.0 '[{"license":{"id":"MIT"}},{"license":{"id":"GPL-3.0-only"}}]'
expect pass "in-repo module is ignored" $S example.com/self/x v0.0.0 null
expect pass "go-digest has a disposition" $S github.com/opencontainers/go-digest v1.0.0 "$(id CC-BY-SA-4.0)" "$real_policy"
expect fail "go-digest without the disposition" $S github.com/opencontainers/go-digest v1.0.0 "$(id CC-BY-SA-4.0)"
expect warn "integration module only warns" example.com/self/integration example.com/a v1.0.0 "$(id GPL-3.0-only)"

# Fail-open parser cases: free text or a broken expression is an unknown license, not a pass.
expect fail "name: two licenses in free text (Apache first)" $S example.com/a v1.0.0 '[{"license":{"name":"Apache-2.0 GPL-3.0-only"}}]'
expect fail "name: two licenses in free text (MIT first)" $S example.com/a v1.0.0 '[{"license":{"name":"MIT GPL-3.0-only"}}]'
expect fail "expression: missing closing parenthesis" $S example.com/a v1.0.0 "$(lexpr '(MIT OR GPL-3.0-only')"
expect fail "expression: trailing operator" $S example.com/a v1.0.0 "$(lexpr 'MIT OR')"
expect fail "expression: trailing token" $S example.com/a v1.0.0 "$(lexpr 'MIT) GPL-3.0-only')"
expect fail "expression: WITH without exception" $S example.com/a v1.0.0 "$(lexpr 'MIT WITH')"
expect pass "expression: valid WITH on an allowed id" $S example.com/a v1.0.0 "$(lexpr 'Apache-2.0 WITH LLVM-exception')"
expect pass "expression: nested parentheses" $S example.com/a v1.0.0 "$(lexpr '((MIT))')"

# Path boundary of ignoreModulePrefixes.
expect pass "ignored prefix itself" $S example.com/self v0.0.0 "$(id GPL-3.0-only)"
expect fail "prefix without a path boundary is not ignored" $S example.com/self-evil v1.0.0 "$(id GPL-3.0-only)"
expect fail "prefix sibling with a suffix is not ignored" $S example.com/selfish/x v1.0.0 "$(id GPL-3.0-only)"

# A disposition covers only the licenses it lists.
expect fail "disposition does not cover a denied license" $S example.com/docs-license v1.0.0 "$(id GPL-3.0-only)"
expect pass "disposition covers its listed license" $S example.com/docs-license v1.0.0 "$(id CC-BY-SA-4.0)"
expect fail "disposition: listed plus unlisted denied license" $S example.com/docs-license v1.0.0 '[{"license":{"id":"CC-BY-SA-4.0"}},{"license":{"id":"GPL-3.0-only"}}]'
expect fail "disposition for UNDETECTED does not cover a denied license" $S example.com/pinned v1.0.0 "$(id GPL-3.0-only)"
expect fail "disposition without UNDETECTED does not cover no license" $S example.com/docs-license v1.0.0 null

# A disposition module ending in /* covers the modules below that path, not the path itself or a sibling.
expect pass "prefix disposition covers a submodule" $S golang.org/x/net v0.1.0 "$(id BSD-Source-Code)" "$real_policy"
expect pass "prefix disposition covers a nested path" $S golang.org/x/exp/typeparams v0.1.0 "$(id BSD-Source-Code)" "$real_policy"
expect fail "prefix disposition does not cover the bare path" $S golang.org/x v0.1.0 "$(id BSD-Source-Code)" "$real_policy"
expect fail "prefix disposition does not cover a sibling" $S golang.org/xx/net v0.1.0 "$(id BSD-Source-Code)" "$real_policy"
expect fail "prefix disposition covers only its listed license" $S golang.org/x/net v0.1.0 "$(id GPL-3.0-only)" "$real_policy"

# A license recorded as evidence (cyclonedx-gomod's usual form) counts like a declared one.
rm -rf "$tmp/s" && mkdir "$tmp/s"
sbom "$tmp/s/a.cdx.json" $S example.com/a v1.0.0 null
jq '.components[0].evidence = {licenses: [{license: {id: "MIT"}}]}' "$tmp/s/a.cdx.json" >"$tmp/s/b.cdx.json" && rm "$tmp/s/a.cdx.json"
rc=0; "$check" -p "$tmp/policy.json" "$tmp/s" >/dev/null 2>&1 || rc=$?
verdict "$((rc != 0))" "evidence license" "rc=$rc"
# An empty declared list falls back to the evidence too.
jq '.components[0].licenses = []' "$tmp/s/b.cdx.json" >"$tmp/s/c.cdx.json" && rm "$tmp/s/b.cdx.json"
rc=0; "$check" -p "$tmp/policy.json" "$tmp/s" >/dev/null 2>&1 || rc=$?
verdict "$((rc != 0))" "evidence license with an empty declared list" "rc=$rc"

# An SBOM without components (a module with no dependencies) has no findings; the other SBOMs are still checked.
rm -rf "$tmp/s" && mkdir "$tmp/s"
jq -n '{bomFormat: "CycloneDX", metadata: {component: {name: "example.com/self/empty"}}}' >"$tmp/s/empty.cdx.json"
rc=0; out=$("$check" -p "$tmp/policy.json" "$tmp/s" 2>&1) || rc=$?
verdict "$((rc != 0))" "SBOM without components passes" "rc=$rc out=$out"
sbom "$tmp/s/a.cdx.json" $S example.com/a v1.0.0 "$(id GPL-3.0-only)"
rc=0; out=$("$check" -p "$tmp/policy.json" "$tmp/s" 2>&1) || rc=$?
if [ "$rc" -eq 1 ] && grep -q '^FAIL  example.com/a@' <<<"$out"; then pass "SBOM without components does not hide another SBOM's finding"; else fail "SBOM without components next to a failing one: rc=$rc out=$out"; fi
jq '.components = "x"' "$tmp/s/empty.cdx.json" >"$tmp/s/bad.cdx.json"
rc=0; "$check" -p "$tmp/policy.json" "$tmp/s" >/dev/null 2>&1 || rc=$?
verdict "$((rc != 2))" "components that is not an array exits 2" "rc=$rc"

# Usage and policy errors exit 2.
rc=0; "$check" >/dev/null 2>&1 || rc=$?
verdict "$((rc != 2))" "no argument exits 2" "rc=$rc"
jq '.dispositions += [{"module": "example.com/x", "reason": " "}]' "$tmp/policy.json" >"$tmp/bad.json"
rc=0; "$check" -p "$tmp/bad.json" "$tmp/s" >/dev/null 2>&1 || rc=$?
verdict "$((rc != 2))" "disposition without a reason exits 2" "rc=$rc"
jq '.denied += ["MIT"]' "$tmp/policy.json" >"$tmp/bad.json"
rc=0; "$check" -p "$tmp/bad.json" "$tmp/s" >/dev/null 2>&1 || rc=$?
verdict "$((rc != 2))" "an id in two lists exits 2" "rc=$rc"

# Policy schema errors exit 2 with a message and no jq noise.
bad() { # NAME JQ-FILTER MESSAGE-PATTERN
  jq "$2" "$tmp/policy.json" >"$tmp/bad.json"
  local out rc=0
  out=$("$check" -p "$tmp/bad.json" "$tmp/s" 2>&1) || rc=$?
  if [ "$rc" -eq 2 ] && grep -q -- "$3" <<<"$out" && ! grep -q 'jq: error' <<<"$out"; then pass "$1"; else fail "$1: rc=$rc out=$out"; fi
}
sbom "$tmp/s/a.cdx.json" $S example.com/a v1.0.0 "$(id MIT)"
bad "disposition without licenses" '.dispositions += [{"module":"example.com/x","reason":"r"}]' 'licenses must be'
bad "disposition with empty licenses" '.dispositions += [{"module":"example.com/x","licenses":[],"reason":"r"}]' 'licenses must be'
bad "disposition with non-string version" '.dispositions += [{"module":"example.com/x","version":1,"licenses":["MIT"],"reason":"r"}]' 'version must be'
bad "disposition with a bad reviewed date" '.dispositions += [{"module":"example.com/x","licenses":["MIT"],"reviewed":"2026-02-31","reason":"r"}]' 'reviewed must be'
bad "disposition with a malformed reviewed date" '.dispositions += [{"module":"example.com/x","licenses":["MIT"],"reviewed":"yesterday","reason":"r"}]' 'reviewed must be'
bad "duplicate dispositions" '.dispositions += [.dispositions[0]]' 'duplicate disposition'
bad "list that is not an array" '.allowed = "MIT"' 'allowed must be'
bad "missing list" 'del(.warnOnlySbomModules)' 'warnOnlySbomModules must be'
bad "dispositions not an array" '.dispositions = {}' 'dispositions must be an array'
echo '{' >"$tmp/bad.json"
rc=0; out=$("$check" -p "$tmp/bad.json" "$tmp/s" 2>&1) || rc=$?
if [ "$rc" -eq 2 ] && grep -q 'not valid JSON' <<<"$out"; then pass "malformed policy JSON exits 2"; else fail "malformed JSON: rc=$rc out=$out"; fi

# warnOnlySbomModules must name real modules: a rename would silently make a shipped module fail-hard or a
# warn-only one disappear. sbom-generate.sh records each module's path from its go.mod.
paths="$(git ls-files '*go.mod' | while read -r f; do awk '$1 == "module" { print $2; exit }' "$f"; done)"
for w in $(jq -r '.warnOnlySbomModules[]' "$real_policy"); do
  if grep -qxF "$w" <<<"$paths"; then pass "warnOnlySbomModules entry $w is a module"; else fail "warnOnlySbomModules entry $w is not a go.mod module path"; fi
done

# The committed policy must be valid.
rm -rf "$tmp/s" && mkdir "$tmp/s" && sbom "$tmp/s/a.cdx.json" x y v1 "$(id MIT)"
rc=0; "$check" -p "$real_policy" "$tmp/s" >/dev/null 2>&1 || rc=$?
verdict "$((rc != 0))" "committed policy is valid" "rc=$rc"

if [ "$failures" -gt 0 ]; then
  echo "$failures failure(s)" >&2
  exit 1
fi
echo "All tests passed."
