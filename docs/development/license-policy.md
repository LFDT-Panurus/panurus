# Dependency License Policy

CI checks the license of every Go dependency against one machine-readable policy file,
[`license-policy.json`](license-policy.json). This page explains the file, the check, and what to do when the
check fails. [License Dispositions](license-dispositions.md) records the decisions behind the individual entries.

The policy covers licenses only. It sets no threshold for vulnerabilities (`make govulncheck` checks those).

## 1. How the check works

1. `ci/scripts/sbom-generate.sh` builds one CycloneDX SBOM per Go module with `cyclonedx-gomod`. The
   [`bom.yml`](https://github.com/LFDT-Panurus/panurus/blob/main/.github/workflows/bom.yml) workflow uses the same script.
2. `ci/scripts/license-check.sh` reads the SBOMs and the policy. It uses `jq` only.
3. The check classifies the license of each dependency. A finding is a dependency that is not allowed and has no
   disposition.

| Module group | Result of a finding |
| --- | --- |
| Shipped: the root module, `cmd/*`, and every other module except the two below | `FAIL`. The check exits 1. |
| `integration` and `tools` (`warnOnlySbomModules`) | `WARN`. The check exits 0. |

Modules of this repository (`ignoreModulePrefixes`) are not checked. A prefix matches the module itself and its sub-paths (`prefix/...`), not `prefix-other`.
`warnOnlySbomModules` lists module paths exactly; `make license-policy-check-test` checks that each is a module of this repository.

### Classes

| Class | Meaning | Result without a disposition |
| --- | --- | --- |
| `allowed` | Permissive license. | Pass. |
| `reviewRequired` | Weak copyleft or an unclear license. A maintainer decides. | Finding. |
| `denied` | Strong copyleft or a license that does not fit software. | Finding. |
| not in any list | A license the policy does not know. | Finding. |
| none detected | The scanner found no license. | Finding. |

### Expressions and several licenses

- `A OR B` passes when any option is `allowed`. `A AND B` passes only when all are `allowed`. `AND` binds tighter
  than `OR`. Parentheses and `WITH` are read. A `WITH` exception uses the id of the whole phrase if it is listed, else the base id.
- A module with several license files has several entries in the SBOM. All of them must pass (`AND`).
- A license entry that is only a name, not an SPDX id, is not in any list. Free text with spaces
  (`Apache-2.0 GPL-3.0-only`) is not split: if it is not a complete, valid SPDX expression, it counts as an unknown license.
  An expression with a missing `)`, a missing operand, or trailing tokens is also an unknown license.
- `reviewRequired` behaves as "fail unless a disposition covers the license". It is not a warning.

### Dispositions

A disposition records that a maintainer verified the real license of a module. It covers the licenses it lists, also `denied` ones.
Use it for scanner errors, such as a documentation license, and for reviewed `reviewRequired` licenses.

```json
{
  "module": "github.com/opencontainers/go-digest",
  "licenses": ["CC-BY-SA-4.0"],
  "reviewed": "2026-12-02",
  "reason": "Code license is Apache-2.0 ..."
}
```

- `module` is required and exact.
- `licenses` is required: the SPDX ids or expressions (as the scanner reports them) that the disposition covers. A license of the module that is not listed is evaluated normally, so a new or changed license still fails.
- `UNDETECTED` in `licenses` covers a module for which the scanner found no license. It is a sentinel, not an SPDX id.
- `version` is optional. Without it, the disposition covers every version. With it, only that version.
- `reviewed` is optional: the date of the review, `YYYY-MM-DD`. The check validates it.
- `reason` is required. State what you verified and where (the `LICENSE` file and the version).
- One module and version can have one disposition only.
- The check validates the whole policy first (keys, types, duplicates, dates, an SPDX id in two lists) and exits 2 with a message on any error.

## 2. Running the check

```bash
go install github.com/CycloneDX/cyclonedx-gomod/cmd/cyclonedx-gomod@v1.12.0
make license-policy-check            # builds the SBOMs (network, about 90 s), then checks
make license-policy-check SBOM_DIR=sbom   # reuse SBOMs, for example the bom.yml artifact
make license-policy-check-test       # offline test with fixture SBOMs; part of make checks-fast
```

[`license-policy.yml`](https://github.com/LFDT-Panurus/panurus/blob/main/.github/workflows/license-policy.yml)
runs the check on pull requests that touch a `go.mod`, a `go.sum`, the policy, or the scripts, and every night.
Mark its `License policy` job as a required check on `main` to block merges.

## 3. A check fails

A line shows the severity, the module, the license, and the SBOMs that contain it:

```text
FAIL  github.com/example/dep@v1.2.3  license=MPL-2.0  review-required license  (in: panurus,node)
```

1. Read the `LICENSE` of that version in the module cache (`$(go env GOMODCACHE)`). Do not trust the scanner.
2. If the license is really outside the policy, remove or replace the dependency. `go-uuid` was replaced this way ([record](license-dispositions.md)).
3. If the license is fine, or the scanner is wrong, add a disposition to `license-policy.json` with the scanner's license in `licenses` and the verified license in the reason. Add a row to [License Dispositions](license-dispositions.md) when the case needs more explanation.
4. If a license id is new and acceptable for all modules, add it to `allowed`. This changes the policy for the whole project: a maintainer decides.
5. Run `make license-policy-check-test`, then `make license-policy-check`.

## 4. Release gate

`make release-preflight` runs the scan and reports `NOT OK  license policy` on a finding, as
[Release Scripts](release-scripts.md#24-release-preflightsh) describes.

`release.yml` must run the same check before it publishes. Add this step to the job that runs before the tag is pushed
or the release is created, after Go is set up:

```yaml
- name: Check dependency licenses
  run: |
    go install github.com/CycloneDX/cyclonedx-gomod/cmd/cyclonedx-gomod@v1.12.0
    ci/scripts/sbom-generate.sh sbom
    ci/scripts/license-check.sh sbom
```

Until the step exists, a release is gated only by the manual preflight.
