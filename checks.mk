.PHONY: checks
checks: checks-fast checks-heavy

.PHONY: checks-fast
# fast checks — textual, plus the token-api guard's import-graph walk. Cheap enough
# to gate the integration-test matrix on. Run in CI's 'checks' job.
checks-fast: licensecheck gofmt goimports misspell ineffassign protos-lint buf-format token-api-no-fsc-check tidy-check unit-tests-check unit-tests-mk-test gomod-requires-check gomod-requires-check-test module-graph-check module-graph-check-test pr-issue-check-test license-policy-check-test sbom-generate-test shellcheck

.PHONY: token-api-no-fsc-check
# check that token, token/token and token/driver carry no fabric-smart-client
# reference, directly or transitively (issue #2890)
token-api-no-fsc-check:
	@./ci/scripts/token-api-no-fsc-check.sh

.PHONY: license-policy-check-test
# offline test of ci/scripts/license-check.sh (dependency license policy)
license-policy-check-test:
	@./ci/scripts/license-check-test.sh

.PHONY: sbom-generate-test
# offline test of ci/scripts/sbom-generate.sh, with stub go and cyclonedx-gomod
sbom-generate-test:
	@./ci/scripts/sbom-generate-test.sh

.PHONY: license-policy-check
# check dependency licenses against docs/development/license-policy.json. Builds one CycloneDX SBOM
# per Go module (needs network and cyclonedx-gomod: go install
# github.com/CycloneDX/cyclonedx-gomod/cmd/cyclonedx-gomod@$(cat ci/scripts/cyclonedx-gomod.version)),
# then runs the check. Not part of 'checks': it is slow. CI runs it in license-policy.yml.
# Set SBOM_DIR to reuse existing SBOMs.
license-policy-check:
	@dir="$(SBOM_DIR)"; \
	if [ -z "$$dir" ]; then \
		dir=$$(mktemp -d); trap 'rm -rf "$$dir"' EXIT; \
		./ci/scripts/sbom-generate.sh "$$dir" || exit 1; \
	fi; \
	./ci/scripts/license-check.sh "$$dir"

# Shell scripts that shellcheck covers. Add a script here when it passes; the older scripts do not yet.
SHELLCHECK_FILES := ci/scripts/build_fabric.sh ci/scripts/license-check.sh ci/scripts/license-check-test.sh \
	ci/scripts/sbom-generate.sh ci/scripts/sbom-generate-test.sh ci/scripts/release-preflight.sh

.PHONY: shellcheck
# lint the shell scripts in SHELLCHECK_FILES with shellcheck (.shellcheckrc holds the options).
# Install it with 'brew install shellcheck' or 'apt-get install shellcheck'.
shellcheck:
	@command -v shellcheck >/dev/null 2>&1 || { echo "shellcheck is not installed (brew install shellcheck, apt-get install shellcheck)" >&2; exit 1; }
	@shellcheck $(SHELLCHECK_FILES)

.PHONY: pr-issue-check-test
# offline test of ci/scripts/pr-issue-check.sh (PR metadata workflow)
pr-issue-check-test:
	./ci/scripts/pr-issue-check-test.sh

.PHONY: checks-heavy
# compile-heavy static analysis (invokes the Go type-checker across all
# modules). Kept off the integration-test critical path — run in CI's parallel
# 'lint' job alongside golangci-lint. govulncheck also needs network access to
# fetch the vuln database, another reason to keep it off that critical path.
checks-heavy: govet gofix staticcheck govulncheck api-surface-check

# modules whose packages the API-surface checks load: every tracked module but tools, which only
# pins tool versions. cmd/profiler is not in GO_MODULES, but its uses of root packages count.
API_SURFACE_MODULES = $(filter-out tools,$(TIDY_GO_MODULES))
API_SURFACE_TOOL := go run ./ci/scripts/internal/apisurface/cmd/apisurface

.PHONY: api-surface-check
# API-surface guardrails (issue #2738, docs/development/api-surface.md): no public signature names
# an internal/ type, and the exported identifiers no other package names, and the counterfeiter
# outputs in public packages, match the baselines in ci/apisurface. Type-checks every module, so
# it is a heavy check.
api-surface-check:
	@echo "Checking the API surface..."
	@$(API_SURFACE_TOOL) $(API_SURFACE_MODULES)

.PHONY: api-surface-baseline
# rewrite the baselines in ci/apisurface from the working tree. Commit the result and say in the
# PR why the list grew, if it did.
api-surface-baseline:
	@$(API_SURFACE_TOOL) -update $(API_SURFACE_MODULES)

.PHONY: checks-no-tidy
# same as 'checks' but without tidy-check; for use after a workflow step that
# already rewrote go.mod/go.sum to a new dependency version and ran 'make tidy'
# itself, where tidy-check's git-diff-against-HEAD heuristic would always fail
checks-no-tidy: licensecheck gofmt goimports govet gofix misspell ineffassign staticcheck govulncheck protos-lint buf-format token-api-no-fsc-check

.PHONY: licensecheck
licensecheck:
	@echo Running license check
	@for dir in $(GO_MODULES); do \
		echo "  Checking licenses in module: $$dir"; \
		(cd $$dir && find . -path './.git' -prune -o -name '*.go' -not -name '*.pb.go' -print | xargs addlicense -check) || (echo "Missing license headers in $$dir"; exit 1); \
	done
	@echo "  Checking licenses in shell and Python scripts"
	@git ls-files -z '*.sh' '*.py' | xargs -0 addlicense -check || (echo "Missing license headers in scripts"; exit 1)

.PHONY: gofmt
gofmt:
	@echo Running gofmt
	@for dir in $(GO_MODULES); do \
		echo "  Checking format in module: $$dir"; \
		(cd $$dir && { \
			OUTPUT="$$(find . -path './.git' -prune -o -name '*.go' -not -name '*.pb.go' -print | xargs gofmt -l -s || true)"; \
			if [ -n "$$OUTPUT" ]; then \
				echo "The following gofmt issues were flagged in $$dir:"; \
				echo "$$OUTPUT"; \
				echo "The gofmt command 'gofmt -l -s -w' must be run for these files"; \
				exit 1; \
			fi; \
		}) || exit 1; \
	done

.PHONY: goimports
goimports:
	@echo Running goimports
	@for dir in $(GO_MODULES); do \
		echo "  Checking imports in module: $$dir"; \
		(cd $$dir && { \
			OUTPUT="$$(find . -path './.git' -prune -o -name '*.go' -not -name '*.pb.go' -print | xargs goimports -l || true)"; \
			if [ -n "$$OUTPUT" ]; then \
				echo "The following files contain goimports errors in $$dir:"; \
				echo "$$OUTPUT"; \
				echo "The goimports command 'goimports -l -w' must be run for these files"; \
				exit 1; \
			fi; \
		}) || exit 1; \
	done

.PHONY: govet
govet:
	@echo Running go vet
	@for dir in $(GO_MODULES); do \
		echo "  Checking module: $$dir"; \
		(cd $$dir && go vet -all $$(go list ./...)) || exit 1; \
	done

.PHONY: gofix
gofix:
	@echo Running go fix
	@for dir in $(GO_MODULES); do \
		echo "  Checking module: $$dir"; \
		(cd $$dir && { \
			OUTPUT="$$(go fix -diff ./... 2>&1 | grep -v '^go: warning:' | grep -v '^no packages to fix')"; \
			if [ -n "$$OUTPUT" ]; then \
				echo "go fix found modernization opportunities in $$dir:"; \
				echo "$$OUTPUT"; \
				echo ""; \
				echo "Run 'make gofix-apply' to apply these changes automatically."; \
				exit 1; \
			fi; \
		}) || exit 1; \
	done
	@echo "✓ No go fix suggestions - code is up to date."

.PHONY: gofix-apply
gofix-apply:
	@echo Applying go fix to all modules
	@for dir in $(GO_MODULES); do \
		echo "  Applying fixes to module: $$dir"; \
		(cd $$dir && go fix ./...); \
	done
	@echo "✓ go fix applied to all modules."

.PHONY: misspell
misspell:
	@echo Running misspell
	@for dir in $(GO_MODULES); do \
		echo "  Checking spelling in module: $$dir"; \
		(cd $$dir && { \
			OUTPUT="$$(find . -path './.git' -prune -o -type f -print | grep -v '.golangci.yml' | grep -v 'testdata' | xargs misspell || true)"; \
			if [ -n "$$OUTPUT" ]; then \
				echo "The following files in $$dir have spelling errors:"; \
				echo "$$OUTPUT"; \
				exit 1; \
			fi; \
		}) || exit 1; \
	done

.PHONY: staticcheck
staticcheck:
	@echo Running staticcheck
	@for dir in $(GO_MODULES); do \
		echo "  Checking module: $$dir"; \
		(cd $$dir && { \
			OUTPUT="$$(staticcheck -tests=false ./... | grep -v .pb.go || true)"; \
			if [ -n "$$OUTPUT" ]; then \
				echo "The following staticcheck issues were flagged in $$dir:"; \
				echo "$$OUTPUT"; \
				exit 1; \
			fi; \
		}) || exit 1; \
	done

.PHONY: govulncheck
# scan for known vulnerabilities in the module's dependencies, restricted to
# vulnerabilities reachable from actually-called code (govulncheck's call-graph
# analysis, as opposed to a plain dependency-version scan). Findings listed in
# ci/govulncheck-allowlist.txt (e.g. no fix published upstream) don't fail the
# build; see that file for the reasoning behind each entry.
govulncheck:
	@echo Running govulncheck
	@for dir in $(GO_MODULES); do \
		echo "  Checking module: $$dir"; \
		(cd $$dir && $(CURDIR)/ci/scripts/govulncheck.sh) || exit 1; \
	done

.PHONY: gocyclo
gocyclo:
	@echo Running gocyclo
	@gocyclo -over 15 $(shell go list -f '{{.Dir}}' ./...) || (echo "Found some code with a Cyclomatic complexity over 15! Better refactor"; exit 1;)

.PHONY: ineffassign
ineffassign:
	@echo Running ineffassign
	@for dir in $(GO_MODULES); do \
		echo "  Checking module: $$dir"; \
		(cd $$dir && ineffassign $$(go list -f '{{.Dir}}' ./...)) || exit 1; \
	done

.PHONY: protos-lint
protos-lint:
	@echo "Linting protobuf files..."
	@buf lint

.PHONY: buf-format
buf-format:
	@echo "Checking protobuf formatting..."
	@buf format -d --exit-code

# literal '#': Make treats a bare '#' as a comment, and buf's git-input syntax
# (.git#branch=...) needs one, so build it via an escaped-hash variable.
BUF_HASH := \#
# branch the protos are checked on: the PR base branch or the pushed branch in CI
# (where the checkout may be detached), else the local branch.
BUF_BRANCH = $(or $(GITHUB_BASE_REF),$(GITHUB_REF_NAME),$(shell git rev-parse --abbrev-ref HEAD 2>/dev/null))
# last final tag of the branch's own line (release-X.Y -> vX.Y.*) reachable from
# HEAD, pre-releases excluded. Needs the tags in .git.
BUF_RELEASE_TAG = $(shell git describe --tags --abbrev=0 --match 'v$(patsubst release-%,%,$(BUF_BRANCH)).*' --exclude '*-*' 2>/dev/null)
# tip of the release branch: the local branch if present, else origin's (CI).
BUF_RELEASE_BRANCH = $(if $(shell git rev-parse --verify -q 'refs/heads/$(BUF_BRANCH)' 2>/dev/null),branch=$(BUF_BRANCH),ref=origin/$(BUF_BRANCH))
# base git ref to diff the working tree's protos against, using buf.yaml's
# `breaking:` ruleset. On a release-X.Y branch it defaults to the last vX.Y.Z tag,
# or to the branch tip before vX.Y.0 exists. Otherwise it defaults to the local
# 'main' branch. CI's 'proto-breaking' job also runs it against the PR's base ref.
BUF_BREAKING_AGAINST ?= $(if $(filter release-%,$(BUF_BRANCH)),.git$(BUF_HASH)$(if $(BUF_RELEASE_TAG),tag=$(BUF_RELEASE_TAG),$(BUF_RELEASE_BRANCH)),.git$(BUF_HASH)branch=main)

.PHONY: protos-breaking
# detect backward-incompatible protobuf changes (wire-format breaks) against a
# base ref. Not part of 'checks-fast'/'checks': it is comparative (needs a base
# ref) and so has no meaning for a plain push — it runs PR-only in CI. Requires
# the base ref to be present in .git.
protos-breaking:
	@echo "Checking protobuf backward compatibility against '$(BUF_BREAKING_AGAINST)'..."
	@buf breaking --against '$(BUF_BREAKING_AGAINST)'

.PHONY: gomod-requires-check
# check that every Panurus require is a published LFDT-path release with a local replace, and that
# no go.mod has a toolchain line
gomod-requires-check:
	@./ci/scripts/gomod-requires-check.sh

.PHONY: gomod-requires-check-test
# test ci/scripts/gomod-requires-check.sh
gomod-requires-check-test:
	@./ci/scripts/gomod-requires-check-test.sh

.PHONY: module-graph-check
# check that the module graph resolves in every tracked go.mod ('go list -m all' exits 0
# even when it cannot resolve a module, so the script fails on its error output)
module-graph-check:
	@echo "Checking module graphs resolve..."
	@./ci/scripts/module-graph-check.sh

.PHONY: module-graph-check-test
# test ci/scripts/module-graph-check.sh
module-graph-check-test:
	@./ci/scripts/module-graph-check-test.sh

.PHONY: tidy-check
# check that go modules are tidy (run 'make tidy' to fix)
tidy-check:
	@echo "Checking Go modules are tidy..."
	@for dir in $(TIDY_GO_MODULES); do \
		echo "  Checking module: $$dir"; \
		(cd $$dir && go mod tidy) || exit 1; \
	done
	@if git diff --name-only | grep -qE '(go\.mod|go\.sum)'; then \
		echo ""; \
		echo "The following go.mod/go.sum files are not tidy:"; \
		git diff --name-only | grep -E '(go\.mod|go\.sum)'; \
		echo ""; \
		echo "Run 'make tidy' to fix this."; \
		exit 1; \
	fi
	@echo "✓ All Go modules are tidy."
