#!/usr/bin/env bash
#
# Copyright IBM Corp. All Rights Reserved.
#
# SPDX-License-Identifier: Apache-2.0
#

# Checks that the token API packages carry no Fabric Smart Client (FSC) reference.
# These three packages are the public API most applications consume, so importing
# them must not drag FSC, and its dependency tree, into every consumer's go.mod.
# See issue #2890 and docs/tokenapi.md.
#
# `go list -deps -test` answers this on its own: it walks the packages, their test
# files and everything those reach. The textual grep adds nothing to the verdict -
# it only names the offending file and line, which the graph cannot.
#
# FSC is matched by repository name rather than by its full module path, so a move
# to another GitHub organisation cannot make this check pass vacuously.
#
# Run from the repository root: `make token-api-no-fsc-check`.

set -euo pipefail

FSC='/fabric-smart-client'
# packages the token API dropped together with FSC, matched as import-graph paths
OTHER='^(go\.uber\.org/zap|github\.com/cockroachdb/errors|github\.com/IBM/mathlib|github\.com/LFDT-Panurus/panurus/token/(services|core))(/|$)'

# the packages whose API must stay FSC-free. Their sub-directories (token/driver/mock,
# the generated protos) are separate packages and out of scope.
PKGS=(./token ./token/token ./token/driver)
FILES=(token/*.go token/token/*.go token/driver/*.go)

rc=0

echo "Checking the token API packages carry no fabric-smart-client reference..."

# the verdict: every package the three reach, test files included
if ! graph=$(go list -deps -test "${PKGS[@]}" 2>&1); then
	echo "go list -deps -test failed, so the import graph could not be checked:"
	echo "${graph}" | sed 's/^/  /'
	exit 1
fi
if hits=$(printf '%s\n' "${graph}" | grep "${FSC}" | sort -u); then
	echo "The token API reaches fabric-smart-client:"
	echo "${hits}" | sed 's/^/  /'
	rc=1
fi
# the other dependencies the token API dropped with FSC. The generated protos-go
# packages of token/core and token/services are protobuf leaves; a registry test
# imports them, so they are exempt.
if hits=$(printf '%s\n' "${graph}" | grep -E "${OTHER}" | grep -v '/protos-go/' | sort -u); then
	echo "The token API reaches a dependency it must not carry:"
	echo "${hits}" | sed 's/^/  /'
	rc=1
fi

# the detail: which of their own files to open. grep exits 1 when it finds nothing
# and >1 when it could not read a file, which must not read as "clean".
set +e
files=$(grep -n "${FSC}" "${FILES[@]}")
grep_status=$?
set -e
if [ "${grep_status}" -gt 1 ]; then
	echo "failed reading the token API sources (grep exit ${grep_status})"
	rc=1
elif [ -n "${files}" ]; then
	echo "imported directly by:"
	echo "${files}" | sed 's/^/  /'
	rc=1
fi

if [ "${rc}" -ne 0 ]; then
	echo ""
	echo "The token API (token, token/token, token/driver) must not reference the"
	echo "Fabric Smart Client, in source or in tests, directly or through any package"
	echo "it imports. Declare the behaviour you need as a local interface instead of"
	echo "aliasing an FSC type, and keep FSC in token/services. The same holds for"
	echo "zap, cockroachdb/errors, mathlib, token/services and token/core."
	exit 1
fi

echo "✓ The token API packages carry no fabric-smart-client reference, nor any other forbidden dependency."
