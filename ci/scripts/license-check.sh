#!/usr/bin/env bash
#
# Copyright IBM Corp. All Rights Reserved.
#
# SPDX-License-Identifier: Apache-2.0
#

# Checks the dependency licenses in CycloneDX SBOMs against the policy in
# docs/development/license-policy.json. See docs/development/license-policy.md.
#
# Usage: license-check.sh [-p POLICY] SBOM_DIR_OR_FILE...
#
# A dependency passes when its license is allowed, or when the policy has a disposition for it.
# Anything else is a finding: FAIL for shipped modules, WARN for the modules in the policy's
# warnOnlySbomModules (integration, tools). A SPDX expression passes on OR when any option is
# allowed, and on AND when all are. A module with several license files counts as AND.
# Exit codes: 0 no FAIL, 1 at least one FAIL, 2 usage or policy error.

set -euo pipefail

here=${BASH_SOURCE[0]%/*}
[[ $here != "${BASH_SOURCE[0]}" ]] || here=.
policy="$here/../../docs/development/license-policy.json"

if [[ ${1:-} == -p ]]; then
    [[ $# -ge 2 ]] || { echo "usage: $0 [-p POLICY] SBOM_DIR_OR_FILE..." >&2; exit 2; }
    policy=$2
    shift 2
fi
[[ $# -ge 1 ]] || { echo "usage: $0 [-p POLICY] SBOM_DIR_OR_FILE..." >&2; exit 2; }
command -v jq >/dev/null 2>&1 || { echo "license-check.sh: jq is required" >&2; exit 2; }
[[ -r $policy ]] || { echo "license-check.sh: no policy file $policy" >&2; exit 2; }

files=()
for a in "$@"; do
    if [[ -d $a ]]; then
        for f in "$a"/*.cdx.json; do [[ ! -f $f ]] || files+=("$f"); done
    elif [[ -f $a ]]; then
        files+=("$a")
    else
        echo "license-check.sh: no such file or directory: $a" >&2
        exit 2
    fi
done
[[ ${#files[@]} -gt 0 ]] || { echo "license-check.sh: no SBOM (*.cdx.json) found" >&2; exit 2; }

if ! out=$(jq -r -s --slurpfile policy "$policy" -f "$here/lib/license-check.jq" "${files[@]}"); then
    echo "license-check.sh: invalid policy or SBOM" >&2
    exit 2
fi

fails=0
warns=0
while IFS=$'\t' read -r sev dep ver lic why sboms; do
    [[ -n $sev ]] || continue
    printf '%s  %s@%s  license=%s  %s  (in: %s)\n' "$sev" "$dep" "$ver" "$lic" "$why" "$sboms"
    case $sev in
        FAIL) fails=$((fails + 1)) ;;
        WARN) warns=$((warns + 1)) ;;
    esac
done <<<"$out"

echo "license-check: ${#files[@]} SBOMs, $fails FAIL, $warns WARN"
if [[ $fails -gt 0 ]]; then
    echo "Fix the license or add a disposition: docs/development/license-policy.md" >&2
    exit 1
fi
