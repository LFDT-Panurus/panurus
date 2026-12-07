# Dependency License Policy

CI checks the license of every Go dependency against one machine-readable policy file,
[`license-policy.json`](license-policy.json). This page explains the file, the check, and what to do when the
check fails. [License Dispositions](license-dispositions.md) records the decisions behind the individual entries.

The policy covers licenses only. It sets no threshold for vulnerabilities (`make govulncheck` checks those).

The policy covers the Go modules only, because a release ships only the Go binaries (`.goreleaser.yaml`).
The Python dependencies (`requirements.txt`, `ci/requirements-ruff.txt`) serve the docs site, the benchmark scripts
and linting. A release does not ship them, so the check does not scan them. The shell scripts are not shipped either.
`make licensecheck` checks the license header of the Go, shell and Python files.

## 1. How the check works

1. `ci/scripts/sbom-generate.sh` builds one CycloneDX SBOM per Go module with `cyclonedx-gomod`. It works in a
   temporary copy of the tracked files and never writes to your checkout. A module whose graph does not resolve
   fails the run, as in `make module-graph-check`. The
   [`bom.yml`](https://github.com/LFDT-Panurus/panurus/blob/main/.github/workflows/bom.yml) workflow uses the same script.
   The `cyclonedx-gomod` version is in `ci/scripts/cyclonedx-gomod.version`, the one place that pins it.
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

- `module` is required. It is exact, or it ends in `/*` and then covers every module below that path
  (`golang.org/x/*` covers `golang.org/x/net`, not `golang.org/x` and not `golang.org/xx/net`).
- `licenses` is required: the SPDX ids or expressions (as the scanner reports them) that the disposition covers. A license of the module that is not listed is evaluated normally, so a new or changed license still fails.
- `UNDETECTED` in `licenses` covers a module for which the scanner found no license. It is a sentinel, not an SPDX id.
- `version` is optional. Without it, the disposition covers every version. With it, only that version.
- `reviewed` is optional: the date of the review, `YYYY-MM-DD`. The check validates it.
- `reason` is required. State what you verified and where (the `LICENSE` file and the version).
- One module and version can have one disposition only.
- The check validates the whole policy first (keys, types, duplicates, dates, an SPDX id in two lists) and exits 2 with a message on any error.

## 2. Running the check

```bash
go install github.com/CycloneDX/cyclonedx-gomod/cmd/cyclonedx-gomod@$(cat ci/scripts/cyclonedx-gomod.version)
make license-policy-check            # builds the SBOMs (network, about 90 s), then checks
make license-policy-check SBOM_DIR=sbom   # reuse SBOMs, for example the bom.yml artifact
make license-policy-check-test       # offline test with fixture SBOMs; part of make checks-fast
make sbom-generate-test              # offline test of the SBOM script; part of make checks-fast
make shellcheck                      # lint the scripts of the check; part of make checks-fast
```

The scripts need `jq`. `make shellcheck` needs `shellcheck` (`brew install shellcheck`, `apt-get install shellcheck`).

[`license-policy.yml`](../../.github/workflows/license-policy.yml)
runs the check on pull requests that touch a `go.mod`, a `go.sum`, the policy, or the scripts, and every night
on `main`. The workflow has no `paths:` filter: on a pull request that touches none of those files, the job runs a
one-step scope check and passes without a scan. So you can mark its `License policy` job as a required check on
`main`, and it never stays pending.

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

`release.yml` runs the same check in the `build` job, on the tag, before goreleaser builds the binaries. A finding
fails the job, so no draft Release is made. The step uses the scripts and the policy of the tag: a release branch
that lacks them fails with a message, and needs the backport of this policy.
