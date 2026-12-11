# pinned versions
FABRIC_VERSION ?= 3.1.4
FABRIC_CA_VERSION ?= 1.5.7
FABRIC_TWO_DIGIT_VERSION = $(shell echo $(FABRIC_VERSION) | cut -d '.' -f 1,2)

CHAGUAR_TOOLS_VERSION ?= v1.0.4
CHAGUAR_COMMITTER_VERSION ?= 1.0.8

# need to install fabric binaries outside of panurus' tree for now (due to chaincode packaging issues)
FABRIC_BINARY_BASE=$(PWD)/../fabric
FAB_BINS ?= $(FABRIC_BINARY_BASE)/bin

# integration test options
GINKGO_TEST_OPTS ?=
GINKGO_TEST_OPTS += --keep-going -cover

# Coverage scope for integration tests.
#
# Integration tests run cover-instrumented FSC node binaries whose generated main
# package lives in the `integration` module (see integration/go.mod). `go build -cover`
# defaults -coverpkg to "packages in the main Go module", so without an explicit
# -coverpkg the main-module (`token/...`) packages are NOT instrumented and their
# end-to-end coverage is lost from the report. FSC's builder forwards the environment
# to `go build`, so exporting GOFLAGS with a targeted -coverpkg restores it.
#
# -covermode=atomic is pinned for the same reason: some suites call
# EnableRaceDetector() (see integration/token/test_utils.go), which makes FSC's
# node builder (gexec.Build with -race) require -covermode=atomic for those
# binaries specifically. `go tool covdata` refuses to merge meta-data files that
# don't all share the same counter mode, so every cover-instrumented binary in a
# run -- FSC nodes, the ginkgo suite itself, and the chaincode built by
# ci/external-builders/golang/bin/build -- must agree on one mode; atomic is
# valid with or without -race, so it's the one choice that works everywhere.
COVERPKG ?= github.com/LFDT-Panurus/panurus/...
ifdef GOCOVERDIR
export GOFLAGS := -coverpkg=$(COVERPKG) -covermode=atomic
endif

TOP = .

# include the checks target
include $(TOP)/checks.mk

# Define all Go module directories
GO_MODULES := . integration token/services/storage/db/kvs/hashicorp cmd/artifactgen cmd/tokengen cmd/token_validation_service cmd/skicleanup cmd/tokendiag cmd/node x/token/services/network/evm
TIDY_GO_MODULES := $(GO_MODULES) tools cmd/profiler

# include chaguar target
include $(TOP)/chaguar.mk
# include the interop target
include $(TOP)/interop.mk
# include the fungible target
include $(TOP)/fungible.mk
# include the evm targets
include $(TOP)/evm.mk
# include the unit-test targets
include $(TOP)/unit-tests.mk

all: install-tools install-softhsm checks unit-tests #integration-tests

.PHONY: install-tools
# install tools required for development and testing
install-tools:
# Thanks for great inspiration https://marcofranssen.nl/manage-go-tools-via-go-modules
	@echo Installing tools from tools/tools.go
	@cd tools; cat tools.go | grep _ | awk -F'"' '{print $$2}' | xargs -tI % bash -c 'go install % || (sleep 2 && go install %)'
	@$(MAKE) install-linter-tool

.PHONY: download-fabric
# download fabric binaries
download-fabric:
	./ci/scripts/download_fabric.sh $(FABRIC_BINARY_BASE) $(FABRIC_VERSION) $(FABRIC_CA_VERSION)

.PHONY: build-fabric
# build the fabric binaries from source and install them where download-fabric does.
# Use it where fabric publishes no binaries for the host, e.g. macOS on Apple silicon.
build-fabric:
	./ci/scripts/build_fabric.sh $(FABRIC_BINARY_BASE) $(FABRIC_VERSION) $(FABRIC_CA_VERSION)

.PHONY: benchmark-selector-postgres
# benchmark the token selectors against a real Postgres (needs `make testing-docker-images`).
# BENCH_FILTER narrows the run, e.g. BENCH_FILTER='hot-wallet/.*skipLocked'.
# BENCH_COUNT repeats every case that many times (go test -count) in one go test invocation, so
# the N repeats of every case land in a single output file benchstat can read with -col - see
# "Statistics with benchstat" in token/services/selector/README.md.
BENCH_FILTER ?= .
BENCH_TIME ?= 100x
BENCH_COUNT ?= 1
benchmark-selector-postgres:
	@go test ./token/services/selector/ -run '^$$' -bench 'BenchmarkSelectorPostgres/$(BENCH_FILTER)' -benchtime=$(BENCH_TIME) -count=$(BENCH_COUNT) -benchmem -timeout 90m

.PHONY: install-softhsm
# install softhsm for testing
install-softhsm:
	./ci/scripts/install_softhsm.sh

# The EVM integration suites run against this Besu image.
BESU_IMAGE ?= hyperledger/besu:24.3.0

# The EVM gateway integration suite runs against this fabric-x-evm image.
CHAGUAR_EVM_IMAGE ?= ghcr.io/hyperledger/fabric-x-evm:0.1.3

.PHONY: docker-images
# build/pull docker images needed for testing
docker-images: fabric-docker-images monitoring-docker-images testing-docker-images besu-docker-images chaguar-evm-docker-images

.PHONY: testing-docker-images
# pull docker images for testing (postgres, vault)
testing-docker-images:
	docker pull postgres:16.2-alpine
	docker tag postgres:16.2-alpine fsc.itests/postgres:latest
	docker pull hashicorp/vault

.PHONY: fabric-docker-images
# pull fabric docker images
fabric-docker-images:
	docker pull ghcr.io/hyperledger/fabric-baseos:$(FABRIC_TWO_DIGIT_VERSION)
	docker image tag ghcr.io/hyperledger/fabric-baseos:$(FABRIC_TWO_DIGIT_VERSION) hyperledger/fabric-baseos:latest
	docker pull ghcr.io/hyperledger/fabric-ccenv:$(FABRIC_TWO_DIGIT_VERSION)
	docker image tag ghcr.io/hyperledger/fabric-ccenv:$(FABRIC_TWO_DIGIT_VERSION) hyperledger/fabric-ccenv:latest

.PHONY: monitoring-docker-images
# pull monitoring docker images (explorer, prometheus, grafana, jaeger)
monitoring-docker-images:
	docker pull ghcr.io/hyperledger-labs/explorer-db:2.0.0
	docker pull ghcr.io/hyperledger-labs/explorer:2.0.0
	docker pull ghcr.io/prometheus/prometheus:v3.15.1
	docker pull grafana/grafana:13.3.0
	docker pull cr.jaegertracing.io/jaegertracing/jaeger:2.12.0

.PHONY: integration-tests-nft-dlog
# run nft integration tests with idemix
integration-tests-nft-dlog:
	cd ./integration/token/nft/dlog; export FAB_BINS=$(FAB_BINS); ginkgo $(GINKGO_TEST_OPTS) .

.PHONY: integration-tests-nft-fabtoken
# run nft integration tests with fabtoken
integration-tests-nft-fabtoken:
	cd ./integration/token/nft/fabtoken; export FAB_BINS=$(FAB_BINS); ginkgo $(GINKGO_TEST_OPTS) .

.PHONY: integration-tests-dvp-fabtoken
# run dvp integration tests with fabtoken
integration-tests-dvp-fabtoken:
	cd ./integration/token/dvp/fabtoken; export FAB_BINS=$(FAB_BINS); ginkgo $(GINKGO_TEST_OPTS) .

.PHONY: integration-tests-dvp-dlog
# run dvp integration tests with idemix
integration-tests-dvp-dlog:
	cd ./integration/token/dvp/dlog; export FAB_BINS=$(FAB_BINS); ginkgo $(GINKGO_TEST_OPTS) .


.PHONY: tidy
# tidy up go modules
tidy:
	@echo "Tidying Go modules..."
	@for dir in $(TIDY_GO_MODULES); do \
		echo "  Tidying module: $$dir"; \
		(cd $$dir && go mod tidy); \
	done

.PHONY: clean
# clean up docker artifacts and generated files
clean:
	docker network prune -f
	docker container prune -f
	docker volume prune -f
	rm -rf ./integration/token/*/*/out/
	rm -rf ./integration/token/*/*/testdata/

.PHONY: clean-fabric-peer-images
# clean up fabric peer images
clean-fabric-peer-images:
	docker images -a | grep "_peer.org" | awk '{print $3}' | xargs docker rmi
	docker images -a | grep "_peer_" | awk '{print $3}' | xargs docker rmi

.PHONY: tokengen
# install tokengen tool (must build without cgo; see #1445)
tokengen:
	@cd ./cmd/tokengen/; CGO_ENABLED=0 go install github.com/LFDT-Panurus/panurus/cmd/tokengen

.PHONY: artifactgen
# install artifactgen tool (must build without cgo; see #1445)
artifactgen:
	@cd ./cmd/artifactgen/; CGO_ENABLED=0 go install github.com/LFDT-Panurus/panurus/cmd/artifactgen

.PHONY: skicleanup
# install skicleanup tool (must build without cgo; see #1445)
skicleanup:
	@cd ./cmd/skicleanup/; CGO_ENABLED=0 go install github.com/LFDT-Panurus/panurus/cmd/skicleanup

.PHONY: tokendiag
# install tokendiag tool (must build without cgo; see #1445)
tokendiag:
	@cd ./cmd/tokendiag/; CGO_ENABLED=0 go install github.com/LFDT-Panurus/panurus/cmd/tokendiag

.PHONY: traceinspector
# install traceinspector tool
traceinspector:
	@go install ./token/internal/benchmark/cmd/traceinspector

.PHONY: memcheck
# install memcheck tool
memcheck:
	@go install ./token/internal/benchmark/cmd/memcheck

.PHONY: txgen
# install idemixgen/txgen tool
txgen:
	@go install github.com/IBM/idemix/tools/idemixgen

.PHONY: profile-validator-transfer
# regenerate validator transfer profile documentation
profile-validator-transfer:
	@echo "Regenerating validator transfer profile..."
	@cd cmd/profiler && ./profile.sh BenchmarkValidatorTransfer -f VerifyTokenRequestFromRaw 

.PHONY: profile
# run profiler on any test or benchmark
# Usage: make profile TEST=BenchmarkValidatorTransfer [ROOT=VerifyTokenRequestFromRaw]
# Usage: make profile TEST=TestMyFunction
profile:
	@if [ -z "$(TEST)" ]; then \
		echo "Error: TEST parameter is required"; \
		echo "Usage: make profile TEST=<test_or_benchmark_name> [ROOT=<root_function>]"; \
		echo "Example: make profile TEST=BenchmarkValidatorTransfer ROOT=VerifyTokenRequestFromRaw"; \
		exit 1; \
	fi
	@echo "Running profiler on $(TEST)..."
	@if [ -n "$(ROOT)" ]; then \
		cd cmd/profiler && ./profile.sh $(TEST) -f $(ROOT); \
	else \
		cd cmd/profiler && ./profile.sh $(TEST); \
	fi

.PHONY: clean-all-containers
# clean up all docker containers
clean-all-containers:
	@if [ -n "$$(docker ps -aq)" ]; then docker rm -f $$(docker ps -aq); else echo "No containers to remove"; fi

.PHONY: lint
# run various linters
lint:
	@echo "Running Go Linters..."
	@for dir in $(GO_MODULES); do \
		echo "  Linting module: $$dir"; \
		(cd $$dir && golangci-lint run --color=always --timeout=4m ./...) || exit 1; \
	done

.PHONY: ruff
# lint the Python code with Ruff (pinned in ci/requirements-ruff.txt)
ruff:
	@command -v ruff >/dev/null || { echo "ruff not found; run: pip install --require-hashes -r ci/requirements-ruff.txt" >&2; exit 1; }
	ruff check .

.PHONY: ruff-fix
# lint the Python code with Ruff and apply the safe fixes
ruff-fix:
	@command -v ruff >/dev/null || { echo "ruff not found; run: pip install --require-hashes -r ci/requirements-ruff.txt" >&2; exit 1; }
	ruff check --fix .

.PHONY: lint-auto-fix
# run linters with auto-fix
lint-auto-fix:
	@echo "Running Go Linters with auto-fix..."
	@for dir in $(GO_MODULES); do \
		echo "  Linting module: $$dir"; \
		(cd $$dir && golangci-lint run --color=always --timeout=4m --fix ./...) || exit 1; \
	done

.PHONY: install-linter-tool
# install golangci-lint
# Number of attempts for the CDN download below; overridable, e.g. LINTER_INSTALL_ATTEMPTS=5.
LINTER_INSTALL_ATTEMPTS ?= 3
install-linter-tool:
	@echo "Installing golangci Linter"
# The install script downloads the pinned release binary from GitHub's CDN, which
# intermittently returns 504 (Gateway Time-out). Its own retry budget is too short to
# ride out those windows, so retry up to $(LINTER_INSTALL_ATTEMPTS) times with escalating backoff.
	@for i in $$(seq 1 $(LINTER_INSTALL_ATTEMPTS)); do \
	  curl -sSfL https://raw.githubusercontent.com/golangci/golangci-lint/HEAD/install.sh | sh -s -- -b $(HOME)/go/bin v2.14.0 && break; \
	  if [ "$$i" = "$(LINTER_INSTALL_ATTEMPTS)" ]; then echo "golangci-lint install failed after $(LINTER_INSTALL_ATTEMPTS) attempts" >&2; exit 1; fi; \
	  echo "golangci-lint install attempt $$i failed; retrying in $$((i*10))s" >&2; sleep $$((i*10)); \
	done

.PHONY: fmt
fmt: ## Run gofmt on the entire project
	@echo "Running gofmt..."
	@for dir in $(GO_MODULES); do \
		echo "  Formatting module: $$dir"; \
		(cd $$dir && find . -path './.git' -prune -o -name '*.go' -print | xargs gofmt -l -s -w); \
	done

.PHONY: update-all-deps-latest
update-all-deps-latest: ## Update all dependencies in all Go modules to their latest version
	@branch=$${GITHUB_BASE_REF:-$${GITHUB_REF_NAME:-$$(git rev-parse --abbrev-ref HEAD)}}; \
	case "$$branch" in release-*) \
		echo "update-all-deps-latest: refusing to run on release branch '$$branch'. Release branches take only targeted dependency updates." >&2; \
		exit 1;; \
	esac
	@echo "Updating all dependencies to @latest..."
	@for dir in $$(find . -name "go.mod" -exec dirname {} \;); do \
		echo "=> Updating dependencies in $$dir"; \
		(cd $$dir && go get ./...@latest && go mod tidy); \
	done

.PHONY: docs-install
# Install documentation dependencies
docs-install:
	pip install -r requirements.txt

.PHONY: docs-serve
# Serve documentation locally for development
docs-serve:
	mkdocs serve

.PHONY: docs-build
# Build the static documentation site for production
docs-build:
	mkdocs build --strict

.PHONY: protos-format
protos-format: ## Run buf format to fix protobuf files
	@echo "Fixing protobuf formatting..."
	@buf format -w

.PHONY: protos
# generate protobuf files
protos:
	@echo "Generating protobuf files..."
	@buf generate

.PHONY: update-dep
update-dep:
	@test -n "$(DEP)" || (echo "usage: make update-dep DEP=module/path VER=vX.Y.Z" && exit 1)
	@test -n "$(VER)" || (echo "usage: make update-dep DEP=module/path VER=vX.Y.Z" && exit 1)
	@find . -name go.mod -not -path '*/vendor/*' -exec bash -ec '\
		for mod do \
			dir=$$(dirname "$$mod"); \
			cd "$$dir" || exit 1; \
			if go list -m all | grep -q "^$(DEP) "; then \
				echo "==> $$(pwd)"; \
				go get "$(DEP)@$(VER)" || exit 1; \
			fi; \
			cd - >/dev/null || exit 1; \
		done \
	' bash {} +
	@$(MAKE) tidy

.PHONY: list-dep-modules
list-dep-modules:
	@test -n "$(DEP)" || (echo "usage: make list-dep-modules DEP=module/path" && exit 1)
	@find . -name go.mod -not -path '*/vendor/*' | while read -r mod; do \
		dir=$$(dirname "$$mod"); \
		( \
			cd "$$dir" || exit 1; \
			if go list -m all | grep -q "^$(DEP) "; then \
				echo "$$dir"; \
			fi; \
		); \
	done

#########################
# Release
#########################

.PHONY: release
# run the release state machine (ci/scripts/release.sh). Usage: make release VERSION=v0.29.0 [DRY=1]
release:
	@VERSION="$(VERSION)" DRY="$(DRY)" ./ci/scripts/release.sh

.PHONY: api-report
# report API changes per module. Usage: make api-report [BASE=v0.28.0] [HEAD=HEAD] [MODULES=...] [TAGS=pkcs11] [FORMAT=md|json]
api-report:
	@BASE="$(BASE)" HEAD="$(HEAD)" MODULES="$(MODULES)" TAGS="$(TAGS)" FORMAT="$(FORMAT)" DRY="$(DRY)" ./ci/scripts/api-report.sh

.PHONY: changelog
# write docs/releases/VERSION.md. Usage: make changelog VERSION=v0.29.0 [PREV=v0.28.0] [DRY=1]
changelog:
	@VERSION="$(VERSION)" PREV="$(PREV)" DRY="$(DRY)" ./ci/scripts/changelog.sh

.PHONY: release-preflight
# check the prerequisites of docs/development/release-guide.md, section 1 (read-only)
release-preflight:
	@./ci/scripts/release-preflight.sh

.PHONY: release-status
# report the state of a release and the next action (read-only). Usage: make release-status VERSION=v0.29.0
release-status:
	@VERSION="$(VERSION)" ./ci/scripts/release-status.sh

.PHONY: backport-status
# report the backports of a release line (read-only). Usage: make backport-status LINE=0.29
backport-status:
	@LINE="$(LINE)" ./ci/scripts/backport-status.sh

.PHONY: release-revert
# create the local branch revert-VERSION that reverts the merged release commits; never pushes. Usage: make release-revert VERSION=v0.29.0 [DRY=1]
release-revert:
	@VERSION="$(VERSION)" DRY="$(DRY)" ./ci/scripts/release-revert.sh
