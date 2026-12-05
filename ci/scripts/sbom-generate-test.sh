#!/usr/bin/env bash
#
# Copyright IBM Corp. All Rights Reserved.
#
# SPDX-License-Identifier: Apache-2.0
#

# Tests ci/scripts/sbom-generate.sh offline, with stub go and cyclonedx-gomod tools. Run from the
# repository root: `make sbom-generate-test`.

set -uo pipefail

script=$(pwd)/ci/scripts/sbom-generate.sh
failures=0
pass() { echo "PASS: $1"; }
fail() { echo "FAIL: $1" >&2; failures=$((failures + 1)); }
# verdict STATUS NAME DETAIL: pass when STATUS is 0, else fail with DETAIL.
verdict() { if [ "$1" -eq 0 ]; then pass "$2"; else fail "$2: $3"; fi; }

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

# A repository with two modules, a symlink (the checkout keeps it) and a tracked file deleted in the working tree.
# The module "bad" does not resolve when BAD_FAILS is set.
repo="$tmp/repo"
mkdir -p "$repo/ci/scripts" "$repo/good" "$repo/bad" "$tmp/bin" "$tmp/log"
cp ci/scripts/cyclonedx-gomod.version ci/scripts/module-graph-check.sh "$repo/ci/scripts/"
printf 'module example.com/root\n\ngo 1.22\n' >"$repo/go.mod"
printf 'module example.com/good\n\ngo 1.22\n' >"$repo/good/go.mod"
printf 'module example.com/bad\n\ngo 1.22\n' >"$repo/bad/go.mod"
printf 'example.com/dep v1.0.0 h1:x=\n' >"$repo/good/go.sum"
ln -s go.mod "$repo/link"
echo gone >"$repo/gone.txt"
git -C "$repo" init -q
git -C "$repo" add -A
git -C "$repo" -c user.email=t@example.com -c user.name=t commit -q -m init
# A tracked file deleted in the working tree must not stop the copy.
rm "$repo/gone.txt"

# Stub go: `go list` fails in "bad" when BAD_FAILS is set; the other commands only record themselves.
cat >"$tmp/bin/go" <<'STUB'
#!/usr/bin/env bash
echo "$PWD: go $*" >>"$STUB_LOG/go.log"
case "$1" in
  list) [[ -n ${BAD_FAILS:-} && $PWD == */bad ]] && { echo "go: example.com/root@v0.0.0: unknown revision" >&2; exit 1; } ;;
  mod) [[ $2 == edit ]] && echo "$PWD: $*" >>"$STUB_LOG/edit.log" ;;
esac
exit 0
STUB
# Stub cyclonedx-gomod: write the output file and record the working directory.
cat >"$tmp/bin/cyclonedx-gomod" <<'STUB'
#!/usr/bin/env bash
out=""
while [[ $# -gt 0 ]]; do
  [[ $1 == -output ]] && out=$2
  shift
done
echo '{}' >"$out"
pwd >>"$STUB_LOG/cwd.log"
cat .git >>"$STUB_LOG/gitfile.log" 2>&1
STUB
chmod +x "$tmp/bin/go" "$tmp/bin/cyclonedx-gomod"

before=$(cd "$repo" && git status --porcelain=v1 | wc -l)
rc=0
(cd "$repo" && STUB_LOG="$tmp/log" PATH="$tmp/bin:$PATH" "$script" "$tmp/out" >"$tmp/run.log" 2>&1) || rc=$?

verdict "$rc" "script succeeds" "rc=$rc: $(cat "$tmp/run.log")"
for n in panurus panurus-good panurus-bad; do
  if [ -f "$tmp/out/$n.cdx.json" ]; then pass "writes $n.cdx.json"; else fail "writes $n.cdx.json: missing"; fi
done
if [ ! -s "$tmp/log/edit.log" ]; then pass "does not edit go.mod"; else fail "edits go.mod: $(cat "$tmp/log/edit.log")"; fi
if ! grep -qF "$repo" "$tmp/log/cwd.log"; then pass "runs outside the checkout"; else fail "runs outside the checkout: $(cat "$tmp/log/cwd.log")"; fi
# cyclonedx-gomod reads the module versions from git, so the copy must point at the repository.
gitdir=$(git -C "$repo" rev-parse --absolute-git-dir)
if [ "$(sort -u "$tmp/log/gitfile.log")" = "gitdir: $gitdir" ]; then pass "the copy points at the git dir"; else fail "the copy points at the git dir: $(cat "$tmp/log/gitfile.log")"; fi
after=$(cd "$repo" && git status --porcelain=v1 | wc -l)
verdict "$((after != before))" "leaves the checkout unchanged" "git status changed"
if [ -L "$repo/link" ] && [ -f "$repo/good/go.sum" ]; then pass "keeps the symlink and go.sum of the checkout"; else fail "the checkout lost a file"; fi

# A module graph that does not resolve fails the run before its SBOM.
rc=0
out=$(cd "$repo" && BAD_FAILS=1 STUB_LOG="$tmp/log" PATH="$tmp/bin:$PATH" "$script" "$tmp/out3" 2>&1) || rc=$?
if [ "$rc" -ne 0 ] && [ ! -f "$tmp/out3/panurus-bad.cdx.json" ] && grep -q 'module graph of bad does not resolve' <<<"$out"; then
  pass "fails on a module graph that does not resolve"
else
  fail "fails on a module graph that does not resolve: rc=$rc out=$out"
fi

# A missing cyclonedx-gomod exits 2 with the install command.
rc=0
out=$(cd "$repo" && PATH="/usr/bin:/bin" "$script" "$tmp/out2" 2>&1) || rc=$?
if [ "$rc" -eq 2 ] && grep -q 'go install github.com/CycloneDX/cyclonedx-gomod' <<<"$out"; then pass "missing cyclonedx-gomod exits 2"; else fail "missing cyclonedx-gomod: rc=$rc out=$out"; fi

if [ "$failures" -gt 0 ]; then
  echo "$failures failure(s)" >&2
  exit 1
fi
echo "All tests passed."
