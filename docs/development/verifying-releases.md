# Verifying a Release

A `v*` GitHub Release carries the archives of the `cmd/*` tools, one CycloneDX SBOM per Go module (`*.cdx.json`), `checksums.txt` and `checksums.txt.sigstore.json`. `checksums.txt` lists the archives and the SBOMs. One signature covers all of them.

## Table of Contents

- [1. Verify the assets](#1-verify-the-assets)
    - [1.1 The checksums](#11-the-checksums)
    - [1.2 The signature of checksums.txt](#12-the-signature-of-checksumstxt)
    - [1.3 The build provenance](#13-the-build-provenance)
- [2. Verify the tag author](#2-verify-the-tag-author)
- [3. Go module consumers](#3-go-module-consumers)

## 1. Verify the assets

Download the assets of the release, for example:

```bash
gh release download v0.29.0 --repo LFDT-Panurus/panurus --dir panurus-v0.29.0
cd panurus-v0.29.0
```

### 1.1 The checksums

```bash
sha256sum --check checksums.txt
```

On macOS, use `shasum -a 256 -c checksums.txt`. Both commands need every file listed in `checksums.txt`, so download the whole release. This check is only as trustworthy as `checksums.txt`: verify its signature first.

### 1.2 The signature of checksums.txt

`checksums.txt` is signed keyless with [cosign](https://github.com/sigstore/cosign) by the `publish` job of `release.yml`. The signing certificate names the workflow, not the tag. `release.yml` always runs from `main`, so the identity ends in `@refs/heads/main` for every version:

```bash
cosign verify-blob \
  --bundle checksums.txt.sigstore.json \
  --certificate-identity https://github.com/LFDT-Panurus/panurus/.github/workflows/release.yml@refs/heads/main \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  checksums.txt
```

Do not look for the tag in the identity. It is not there. The workflow checks that the commit it builds is the commit of the tag. A dry run of the workflow signs nothing.

The transparency log can hold signatures of a `checksums.txt` that was never released: a run that signs and then fails to create the Release leaves its entry, and the rerun signs again. Trust the `checksums.txt` that you downloaded from the Release, verified against its own bundle.

The signature binds the workflow identity of `main`, not a version. A valid signature does not tell you which version you hold. The version is in the archive names and in the release notes: check it too.

### 1.3 The build provenance

The same job attests the build provenance of every file listed in `checksums.txt`:

```bash
gh attestation verify <archive> --repo LFDT-Panurus/panurus \
  --signer-workflow LFDT-Panurus/panurus/.github/workflows/release.yml
```

Run it on each archive or SBOM that you use.

## 2. Verify the tag author

A workflow identity cannot sign a git tag. Maintainers sign the release tags with their own keys (`git tag -s`). The file [allowed_signers](allowed_signers) lists the public SSH keys of the maintainers who may sign:

```bash
git clone https://github.com/LFDT-Panurus/panurus && cd panurus
git config gpg.ssh.allowedSignersFile "$PWD/docs/development/allowed_signers"
git tag -v v0.29.0
```

Use the `allowed_signers` file of the `main` branch, and review its history: a key added by an unreviewed commit proves nothing.

The file lives in the repository it protects, so the trust anchor is the review of `main`. The `main` ruleset requires two approvals, including a code owner (`panurus-maintainers`, see `.github/CODEOWNERS`). A person who can merge to `main` with that approval can add a key. A tag signature therefore proves that a key reviewed by the maintainers signed the tag. It does not protect against a compromise of the maintainers or of the ruleset. For a stronger check, pin the file: copy it from a commit that you reviewed and trust, and use that copy. For a GPG-signed tag, import the key of the maintainer and run the same `git tag -v`.

To sign tags, a releaser sets `user.signingkey` and, for an SSH key, `gpg.format`:

```bash
git config --global gpg.format ssh
git config --global user.signingkey ~/.ssh/id_ed25519.pub
```

`make release-preflight` checks both, and signs a throwaway tag in a temporary repository to prove that the key works and that `allowed_signers` lists it. A maintainer adds the matching line to `docs/development/allowed_signers` by PR before the first signed release.

## 3. Go module consumers

The Go module proxy and the checksum database (`go.sum`) verify the content of each module version. The steps above apply to the release assets and to the tag author.
