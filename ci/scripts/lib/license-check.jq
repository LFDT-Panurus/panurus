# Copyright IBM Corp. All Rights Reserved.
#
# SPDX-License-Identifier: Apache-2.0
#
# jq program of ci/scripts/license-check.sh.
# Run: jq -r -s --slurpfile policy POLICY.json -f license-check.jq SBOM...
# Input: the CycloneDX SBOMs, slurped. Output: one tab-separated line per finding:
#   FAIL|WARN <TAB> dependency <TAB> version <TAB> license <TAB> reason <TAB> sboms
# Scores: -1 undetected, 0 denied, 1 unknown, 2 review-required, 3 allowed.

$policy[0] as $p
| [ $p.allowed[], $p.reviewRequired[], $p.denied[] ] as $all
| if ($all | length) != ($all | unique | length) then error("policy: an SPDX id is in more than one list") else . end
| if any($p.dispositions[]; (.module // "") == "" or ((.reason // "") | gsub("\\s"; "") == ""))
  then error("policy: every disposition needs a module and a reason") else . end
| def idscore($id):
    def one: if . as $i | $p.denied | index($i) then 0
      elif . as $i | $p.allowed | index($i) then 3
      elif . as $i | $p.reviewRequired | index($i) then 2
      else 1 end;
    ($id | one) as $s
    | if $s == 1 and ($id | test(" WITH ")) then ($id | split(" WITH ")[0] | one) else $s end;
  # Recursive-descent SPDX expression evaluator. OR takes the best option; AND the worst.
  def pe:
    def atom:
      if .[0] == "(" then
        (.[1:] | pe) as $r | {v: $r.v, rest: $r.rest[1:]}
      else
        .[0] as $id
        | if .[1] == "WITH" then {v: idscore("\($id) WITH \(.[2])"), rest: .[3:]}
          else {v: idscore($id), rest: .[1:]} end
      end;
    def conj: atom | until(.rest[0] != "AND"; .v as $a | (.rest[1:] | atom) as $b | {v: ([$a, $b.v] | min), rest: $b.rest});
    conj | until(.rest[0] != "OR"; .v as $a | (.rest[1:] | conj) as $b | {v: ([$a, $b.v] | max), rest: $b.rest});
  def exprscore:
    gsub("\\("; " ( ") | gsub("\\)"; " ) ") | split(" ") | map(select(length > 0)) | pe | .v;
  def lics: (.licenses // .evidence.licenses // []);
  def licstr: lics | map(.license.id // .license.name // .expression) | join(" AND ");
  def licscore: lics | if length == 0 then -1 else map((.license.id // .license.name // .expression) | exprscore) | min end;
  def disposed($name; $ver):
    any($p.dispositions[]; .module == $name and ((.version // "") == "" or .version == $ver));
  def whytext: {"-1": "no license detected", "0": "denied license", "1": "license not in the policy", "2": "review-required license"};
  [
    .[]
    | (.metadata.component.name // "?") as $mod
    | (if ($p.warnOnlySbomModules | index($mod)) then "WARN" else "FAIL" end) as $sev
    | ($mod | split("/") | last) as $short
    | .components[]
    | select(.name as $n | all($p.ignoreModulePrefixes[]; . as $x | $n | startswith($x) | not))
    | select((licscore) < 3 and (disposed(.name; .version) | not))
    | {sev: $sev, dep: .name, ver: .version, lic: (if licstr == "" then "-" else licstr end), why: (licscore | tostring | whytext[.]), sbom: $short}
  ]
| group_by([.sev, .dep, .ver, .lic, .why])
| .[]
| "\(.[0].sev)\t\(.[0].dep)\t\(.[0].ver)\t\(.[0].lic)\t\(.[0].why)\t\(map(.sbom) | unique | join(","))"
