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
| def idscore($id):
    def one: if . as $i | $p.denied | index($i) then 0
      elif . as $i | $p.allowed | index($i) then 3
      elif . as $i | $p.reviewRequired | index($i) then 2
      else 1 end;
    ($id | one) as $s
    | if $s == 1 and ($id | test(" WITH ")) then ($id | split(" WITH ")[0] | one) else $s end;
  # Recursive-descent SPDX expression evaluator. OR takes the best option; AND the worst.
  # A syntax error raises an error; exprscore turns it into "unknown license".
  def pe:
    def atom:
      if length == 0 then error("missing token")
      elif .[0] == "(" then
        (.[1:] | pe) as $r
        | if $r.rest[0] == ")" then {v: $r.v, rest: $r.rest[1:]} else error("missing )") end
      elif (.[0] | IN("AND", "OR", "WITH", ")")) then error("unexpected " + .[0])
      else
        .[0] as $id
        | if .[1] == "WITH" then
            if ((.[2] // "") | IN("", "AND", "OR", "WITH", "(", ")")) then error("bad exception")
            else {v: idscore("\($id) WITH \(.[2])"), rest: .[3:]} end
          else {v: idscore($id), rest: .[1:]} end
      end;
    def conj: atom | until(.rest[0] != "AND"; .v as $a | (.rest[1:] | atom) as $b | {v: ([$a, $b.v] | min), rest: $b.rest});
    conj | until(.rest[0] != "OR"; .v as $a | (.rest[1:] | conj) as $b | {v: ([$a, $b.v] | max), rest: $b.rest});
  # A text that is not a complete, valid SPDX expression scores 1 (unknown license).
  def exprscore:
    try (gsub("\\("; " ( ") | gsub("\\)"; " ) ") | split(" ") | map(select(length > 0)) | pe
         | if (.rest | length) > 0 then error("trailing tokens") else .v end)
    catch 1;
  # The declared licenses, else the evidence ones. An empty array counts as missing.
  def lics: ([.licenses, .evidence.licenses] | map(select(type == "array" and length > 0)) | first // []);
  def licstr: lics | map(.license.id // .license.name // .expression) | join(" AND ");
  def entry: (.license.id // .license.name // .expression);
  # $dl: the licenses that dispositions cover. A covered entry passes; any other is evaluated.
  def licscore($dl):
    lics | if length == 0 then (if ($dl | index("UNDETECTED")) then 3 else -1 end)
      else map(entry as $e | if ($dl | index($e)) then 3 else ($e | exprscore) end) | min end;
  # A disposition module is exact, or ends in /* to cover every module below that path.
  def modmatch($m; $name): if ($m | endswith("/*")) then ($name | startswith($m[:-1])) else $name == $m end;
  def dlics($name; $ver):
    [ $p.dispositions[] | select(modmatch(.module; $name) and ((.version // "") == "" or .version == $ver)) | .licenses[] ];
  def whytext: {"-1": "no license detected", "0": "denied license", "1": "license not in the policy", "2": "review-required license"};
  [
    .[]
    | (.metadata.component.name // "?") as $mod
    | (if ($p.warnOnlySbomModules | index($mod)) then "WARN" else "FAIL" end) as $sev
    | ($mod | split("/") | last) as $short
    # A module without dependencies has no components field.
    | (.components // [])[]
    | select(.name as $n | all($p.ignoreModulePrefixes[]; . as $x | ($n == $x or ($n | startswith($x + "/"))) | not))
    | dlics(.name; .version) as $dl
    | licscore($dl) as $sc
    | select($sc < 3)
    | {sev: $sev, dep: .name, ver: .version, lic: (if licstr == "" then "-" else licstr end), why: ($sc | tostring | whytext[.]), sbom: $short}
  ]
| group_by([.sev, .dep, .ver, .lic, .why])
| .[]
| "\(.[0].sev)\t\(.[0].dep)\t\(.[0].ver)\t\(.[0].lic)\t\(.[0].why)\t\(map(.sbom) | unique | join(","))"
