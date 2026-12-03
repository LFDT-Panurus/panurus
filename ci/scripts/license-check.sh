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
# A dependency passes when its license is allowed. A disposition passes only the licenses it lists
# (UNDETECTED for no license); any other license of the module is evaluated normally.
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

# Validate the policy up front, so that a malformed policy is a clear message and exit 2.
# shellcheck disable=SC2016
validate='
  def strs: type == "array" and all(.[]; type == "string" and length > 0);
  def date: type == "string" and ((try (strptime("%Y-%m-%d") | mktime | strftime("%Y-%m-%d")) catch null) == .);
  if type != "object" then "the top level must be an object" else
  . as $p
  | ( ["allowed", "reviewRequired", "denied", "ignoreModulePrefixes", "warnOnlySbomModules"][]
      | select(($p[.] | strs) | not) | "\(.) must be an array of non-empty strings" ),
    ( if ($p.dispositions | type) != "array" then "dispositions must be an array" else
      ( $p.dispositions | to_entries[] | .key as $i | .value as $d
        | if ($d | type) != "object" then "dispositions[\($i)] must be an object" else
          ( if ($d.module | type) != "string" or ($d.module | length) == 0 then "dispositions[\($i)]: module must be a non-empty string" else empty end ),
          ( if ($d.reason | type) != "string" or ($d.reason | gsub("\\s"; "") | length) == 0 then "dispositions[\($i)] (\($d.module)): reason must be a non-empty string" else empty end ),
          ( if ($d.licenses | type) != "array" or ($d.licenses | length) == 0 or ($d.licenses | strs | not)
            then "dispositions[\($i)] (\($d.module)): licenses must be a non-empty array of SPDX ids or expressions (or UNDETECTED)" else empty end ),
          ( if ($d | has("version")) and (($d.version | type) != "string" or ($d.version | length) == 0)
            then "dispositions[\($i)] (\($d.module)): version must be a non-empty string" else empty end ),
          ( if ($d | has("reviewed")) and (($d.reviewed | date) | not)
            then "dispositions[\($i)] (\($d.module)): reviewed must be a date YYYY-MM-DD" else empty end )
        end ),
      ( [ $p.dispositions[] | select(type == "object") | [.module, (.version // "")] ] | group_by(.) | .[] | select(length > 1)
        | "duplicate disposition for \(.[0][0]) \(.[0][1])" )
      end ),
    ( [ $p.allowed[]?, $p.reviewRequired[]?, $p.denied[]? ] | group_by(.) | .[] | select(length > 1)
      | "SPDX id \(.[0]) is in more than one list" )
  end'
if ! problems=$(jq -r "$validate" "$policy" 2>/dev/null); then
    echo "license-check.sh: $policy is not valid JSON" >&2
    exit 2
fi
if [[ -n $problems ]]; then
    echo "license-check.sh: invalid policy $policy:" >&2
    while IFS= read -r line; do echo "  - policy: $line" >&2; done <<<"$problems"
    exit 2
fi

errf=$(mktemp)
trap 'rm -f "$errf"' EXIT
if ! out=$(jq -r -s --slurpfile policy "$policy" -f "$here/lib/license-check.jq" "${files[@]}" 2>"$errf"); then
    echo "license-check.sh: invalid SBOM: $(head -n 1 "$errf")" >&2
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
