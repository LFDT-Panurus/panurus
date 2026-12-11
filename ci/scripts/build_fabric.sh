#!/usr/bin/env bash
# Copyright the Hyperledger Fabric contributors. All rights reserved.
#
# SPDX-License-Identifier: Apache-2.0
#
# Build the Fabric and Fabric CA binaries from source and install them where
# download_fabric.sh installs them: <directory>/bin, <directory>/config and
# <directory>/builders/ccaas/bin. Use it where Fabric publishes no binaries for
# the host, for example macOS on Apple silicon (download_fabric.sh fetches
# darwin-amd64 there).
#
# usage: build_fabric.sh <directory> <fabric version> <fabric-ca version>
#   e.g. build_fabric.sh ../fabric 3.1.4 1.5.7
set -euo pipefail

if [ "$#" -ne 3 ]; then
    echo "usage: $0 <directory> <fabric version> <fabric-ca version>" >&2
    exit 2
fi

DEST=$1
VERSION=${2#v}
CA_VERSION=${3#v}
mkdir -p "${DEST}/bin" "${DEST}/config" "${DEST}/builders/ccaas/bin"
DEST=$(cd "${DEST}" && pwd)

command -v go >/dev/null || { echo "go is required" >&2; exit 1; }
command -v git >/dev/null || { echo "git is required" >&2; exit 1; }

HOST_OS=$(go env GOOS)
HOST_ARCH=$(go env GOARCH)

# is_current: the installed peer and fabric-ca-server have the requested versions and run natively
is_current() {
    local peer="${DEST}/bin/peer" ca="${DEST}/bin/fabric-ca-server"
    [ -x "${peer}" ] && [ -x "${ca}" ] && [ -x "${DEST}/builders/ccaas/bin/detect" ] || return 1
    [ "$("${peer}" version 2>/dev/null | sed -ne 's/^ Version: //p')" = "${VERSION}" ] || return 1
    [ "$("${ca}" version 2>/dev/null | sed -ne 's/^ Version: //p')" = "${CA_VERSION}" ] || return 1
    case "${HOST_OS}" in
    darwin)
        local want=${HOST_ARCH/amd64/x86_64}
        lipo -archs "${peer}" 2>/dev/null | tr ' ' '\n' | grep -qx "${want}" || return 1
        lipo -archs "${ca}" 2>/dev/null | tr ' ' '\n' | grep -qx "${want}" || return 1
        ;;
    esac
}

if is_current; then
    echo "Fabric ${VERSION} and Fabric CA ${CA_VERSION} binaries for ${HOST_OS}-${HOST_ARCH} already built in ${DEST}"
    exit 0
fi

WORK=$(mktemp -d)
trap 'rm -rf "${WORK}"' EXIT

clone() {
    local repo=$1 tag=$2 dir=$3
    echo "===> Cloning ${repo} ${tag}"
    git -c advice.detachedHead=false clone -q --depth 1 --branch "${tag}" "https://github.com/hyperledger/${repo}" "${dir}"
}

# build <srcdir> <ldflags> <output dir> <package>...
build() {
    local src=$1 ldflags=$2 out=$3
    shift 3
    for pkg in "$@"; do
        echo "===> Building ${pkg}"
        (cd "${src}" && go build -buildvcs=false -ldflags "${ldflags}" -o "${out}/$(basename "${pkg}")" "${pkg}")
    done
}

clone fabric "v${VERSION}" "${WORK}/fabric"
SHA=$(git -C "${WORK}/fabric" rev-parse --short HEAD)
FABRIC_LDFLAGS="-X github.com/hyperledger/fabric/common/metadata.Version=${VERSION} -X github.com/hyperledger/fabric/common/metadata.CommitSHA=${SHA}"
build "${WORK}/fabric" "${FABRIC_LDFLAGS}" "${DEST}/bin" \
    ./cmd/peer ./cmd/orderer ./cmd/configtxgen ./cmd/configtxlator ./cmd/cryptogen \
    ./cmd/discover ./cmd/osnadmin ./cmd/ledgerutil
cp "${WORK}/fabric"/sampleconfig/*.yaml "${DEST}/config/"

# the chaincode-as-a-service builder, next to bin: the integration tests look for it there
(cd "${WORK}/fabric/ccaas_builder" && for cmd in detect build release; do
    echo "===> Building ccaas builder ${cmd}"
    go build -buildvcs=false -o "${DEST}/builders/ccaas/bin/${cmd}" "./cmd/${cmd}"
done)

clone fabric-ca "v${CA_VERSION}" "${WORK}/fabric-ca"
CA_LDFLAGS="-X github.com/hyperledger/fabric-ca/lib/metadata.Version=${CA_VERSION}"
build "${WORK}/fabric-ca" "${CA_LDFLAGS}" "${DEST}/bin" ./cmd/fabric-ca-client ./cmd/fabric-ca-server

echo "==> Done: Fabric ${VERSION} and Fabric CA ${CA_VERSION} for ${HOST_OS}-${HOST_ARCH} in ${DEST}"
"${DEST}/bin/peer" version | sed -ne 's/^ Version: /peer /p'
