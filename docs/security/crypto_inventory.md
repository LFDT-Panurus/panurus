# Cryptographic Inventory

This page lists the cryptography that the Panurus token drivers and identity services use.
It supports post-quantum (PQ) migration planning.

> **Keep this page current.** When a cryptographic dependency changes, update this page in the same PR.
> This covers a version bump of `IBM/mathlib`, `IBM/idemix`, `consensys/gnark-crypto`,
> `consensys/gnark` or `golang.org/x/crypto`, a new dependency, and a new curve, hash or signature scheme.
> Re-check the versions, curve identifiers and file references below.

Facts on this page come from the code and the `go.mod` files at the time of writing (Panurus `main` at commit `56856528f`; the `go.mod` files declare `go 1.27.4`).
Statements about security assumptions and post-quantum status come from the literature, not from the code.
They are marked **(literature)**.

## Libraries

| Library | Version | Used for |
|---------|---------|----------|
| `github.com/IBM/mathlib` | v0.4.0 (`go.mod:8`) | Pairing-friendly curve groups G1, G2, Gt and scalars Zr. Used by zkatdlog and Idemix. It is also imported in `token/core/common/encoding/asn1`, `token/services/utils` and `token/services/tokens/core/comm`. |
| `github.com/consensys/gnark-crypto` | v0.22.0 (`go.mod:9`) | Native BN254 and BLS12-381 scalar-field arithmetic in the range proofs. Also the backend of the `*_GURVY` mathlib curves. |
| `github.com/IBM/idemix` | v0.4.0 (`go.mod:7`) | Anonymous credentials (Idemix). |
| Go standard library (`crypto/*`) | go directive 1.27.4 | ECDSA, ML-DSA, SHA-2, X.509, random numbers. |
| `golang.org/x/crypto` | v0.59.0 (`go.mod:33`) | SHA-3, ChaCha20. |

The `*_GURVY` mathlib curve names refer to the gnark-crypto backend of mathlib (`mathlib@v0.4.0/math.go`, curve list in the package comment).

## CBOM coverage

[`.github/workflows/bom.yml`](../../.github/workflows/bom.yml) builds a CycloneDX cryptography bill of materials (CBOM) with CBOMkit.
CBOMkit recognizes only the standard-library `crypto` packages (except `crypto/x509`) and the `hkdf`, `pbkdf2` and `sha3` packages of `golang.org/x/crypto`.
It does **not** see `IBM/mathlib`, `IBM/idemix` or `consensys/gnark-crypto` (see the header of `bom.yml`).
The CBOM therefore misses the zero-knowledge proofs, the pairing curves and the Idemix credentials listed below.
This page is the only inventory of those primitives.

## Drivers

### fabtoken (`token/core/fabtoken/v1`)

| Item | Value |
|------|-------|
| Primitives | None for confidentiality. Tokens are stored in the clear. The package imports no `mathlib`, `gnark` or `idemix` code. |
| Signatures | Issuer, auditor and owner identities are X.509 identities. See [X.509 identities](#x509-identities). |
| Curves and parameters | See [X.509 identities](#x509-identities). |
| Security assumptions | Those of the signature scheme in use. |
| Post-quantum status | ECDSA identities are not PQ-safe. ML-DSA identities are supported, so a deployment can use PQ-safe signatures. Tokens are in the clear, so there is no confidentiality to protect. |
| Owning package | `token/core/fabtoken/v1`. The identity code is in `token/services/identity/x509`. |

Evidence: `newDeserializer` in `token/core/fabtoken/v1/driver/deserializer.go` registers the `x509`, HTLC, multisig and bool-policy typed verifier deserializers. Only `x509` brings a signature primitive. The others wrap or compose other identities (see [HTLC (interop) and multisig](#htlc-interop-and-multisig) and [Boolean policy](#boolean-policy)).

### zkatdlog (`token/core/zkatdlog/nogh/v1`)

The driver hides token type and value in Pedersen commitments and proves their validity with zero-knowledge proofs.
`NewDeserializer` in `token/core/zkatdlog/nogh/v1/driver/deserializer.go` registers Idemix and Idemix-pseudonym identities (owners, one per issuer public key), X.509 identities (issuers and auditors), and the HTLC, multisig and bool-policy wrappers. X.509, HTLC, multisig and bool-policy owners are therefore also accepted.

| Primitive | What it does | Owning package |
|-----------|--------------|----------------|
| Pedersen commitment over G1 | Commits to (type hash, value, blinding factor) with three generators. | `token/core/zkatdlog/nogh/v1/token` (`token.go:83-87`), parameters in `.../setup` |
| Hashed blinding factor | `y = SHA-256(domain, type, value, r)` expanded to 512 bits and reduced mod the group order. Binds the commitment to type and value. | `deriveBlindingFactor` in `token/core/zkatdlog/nogh/v1/token/blinding.go` |
| Type-and-sum proof | Sigma protocol: inputs and outputs have the same type and equal total value. | `.../transfer/typeandsum.go` |
| Same-type proof | Sigma protocol: all issued tokens have the same committed type. | `.../issue/sametype.go` |
| Bulletproof range proof | Inner-product-argument (IPA) range proof for committed values. | `.../crypto/rp/bulletproof` |
| CSP range proof | Compressed sigma-protocol range proof. | `.../crypto/rp/csp` |
| Fiat-Shamir transcript | SHA-256 hash chain with domain separation. Challenges map to Zr through the curve's `HashToZr`. See [range-proof transcripts](dlognogh_range_proof_transcripts.md). | `.../crypto/common/transcript.go` |
| Fast RNG | ChaCha20-based random generator for the `BLS12_381_BBS_GURVY_FAST_RNG` curve variant. | `token/core/common/crypto/rng/rng.go` |
| Upgrade proof | Signatures over a challenge, to prove ownership of tokens to upgrade. | `.../crypto/upgrade` |

The range-proof type is `rp.RangeProofType` (Bulletproof) or `rp.CSPRangeProofType` (CSP) (`.../crypto/rp/types.go`).
`tokengen` sets Bulletproof (`cmd/tokengen/cobra/pp/zkatdlognoghv1/gen.go:160`).
The supported bit lengths are 16, 32 and 64 (`.../setup/setup.go:42`).

The folders `pssign`, `ps` and `audit/crypto` do not exist under `token/core/zkatdlog/nogh/v1/crypto` on `main`.
The folders are `common`, `math`, `rp` and `upgrade`.
The auditor check in `.../audit/auditor.go` opens the commitments (it uses `HashToZr` and commitment equality) and adds no extra primitive.

**Curves.** The curve is a field of the public parameters (`PublicParams.Curve`, `.../setup/setup.go:266`).
Panurus accepts any mathlib curve ID that exists in `mathlib.Curves` (the curve ID check in `PublicParams.Validate`, `.../setup/setup.go`).
The named curves in the code are:

| mathlib curve ID | Where it appears |
|------------------|------------------|
| `BN254` | `tokengen` default (`gen.go:142`). Native fast path (`DispatchCurve` in `.../crypto/math/native.go`). Precomputed caches (`init` in `.../crypto/math/curves.go`). |
| `BLS12_381_BBS_GURVY` | `tokengen` with the Aries flag (`gen.go:143-145`). Native fast path. |
| `BLS12_381_BBS`, `BLS12_381_GURVY` | Precomputed caches. Native fast path. `BLS12_381_BBS` is mapped to `BLS12_381_BBS_GURVY` by Idemix (`token/services/identity/idemix/crypto/bccsp.go`). |
| `BLS12_381_BBS_GURVY_FAST_RNG` | Panurus-defined variant with the ChaCha20 RNG (`token/core/common/crypto/math/curves.go`). |

The range proofs use native gnark-crypto arithmetic for BN254 and BLS12-381 only.
For other curves they fall back to mathlib (`DispatchCurve` returns neither flag).
The regression test data of the validation service uses `BLS12_381_BBS_GURVY` (`cmd/token_validation_service/token_validation_service_bench.go:35`).

**Security assumptions (literature).**

* Pedersen commitments: binding rests on the discrete-logarithm (DL) assumption in G1. The blinding factor is not uniform. It is `y = SHA-256(domain, type, value, r)`, so hiding rests on SHA-256 behaving as a random oracle, not on information-theoretic hiding. This was not checked against the zkatdlog security proof.
* Sigma protocols and Bulletproof or CSP range proofs: soundness rests on DL in G1 in the random-oracle model. Non-interactivity uses the Fiat-Shamir transform with SHA-256. The code states no assumption for CSP, and this page did not re-read the cited papers. Not verified.
* The pairing is not used for these proofs. The pairing curves are chosen for the shared mathlib interface and for Idemix.

**Post-quantum status (literature).** Not PQ-safe.
Shor's algorithm breaks DL in G1, so a quantum adversary can open or forge commitments (binding fails) and forge range proofs.
Hiding rests on SHA-256 as a random oracle. Shor's algorithm does not break that assumption, so hiding is expected to survive. This was not checked against the zkatdlog security proof. Binding does not survive.
Issue [panurus#2543](https://github.com/LFDT-Panurus/panurus/issues/2543) tracks a lattice-based primitive.

**Security level (literature).** `BN254` and `FP256BN_AMCL*` are Barreto-Naehrig (BN) curves. Their security margins shrank after the tower-number-field-sieve (TNFS) attacks. BLS12-381 is preferred. mathlib's own comment says BN254 has "tighter security margins than BLS12-381" (`mathlib@v0.4.0/math.go`). This page states no bit figure.

### zkatsnark (pending merge)

> **Pending merge.** The driver is not on `main`.
> It lives on the branch `feature/zkat-snark-driver`, under `x/token/core/zkatsnark` (a separate Go module).
> Everything in this section was read from `origin/feature/zkat-snark-driver` at commit `3508858fa`.
> Re-verify it when the driver merges.

| Item | Value (from the branch) |
|------|--------------------------|
| Module | `x/token/core/zkatsnark/go.mod`: `consensys/gnark v0.16.4`, `consensys/gnark-crypto v0.22.0`, `IBM/mathlib v0.3.2`. |
| Proof systems | `groth16`, `plonk` and `plonkfri` (`nogh/v1/crypto/backend/backend.go`, `NewProofSystemBackend`). Default `groth16` (`crypto/params/params.go`). |
| Outer curve | `ecc.BLS12_381` by default (`DefaultCurve`). `plonkfri` is BN254 only. |
| Commitments and signatures | Value commitments and Schnorr signatures over twisted Edwards curves embedded in the proof system's scalar field: Jubjub (BLS12-381) and Baby Jubjub (BN254) (`crypto/edwards/curves.go`). |
| Hash in circuits | MiMC over the BLS12-381 scalar field (`crypto/mimc/hash.go`) and over the BN254 scalar field (`crypto/mimc/bn254/hash.go`). |
| Hash outside circuits | `crypto/sha256` is imported in `crypto/edwards/schnorr.go`, `crypto/edwards/curve.go`, `crypto/mimc/curve.go`, and in the `plonkfri` `setup.go` and `marshal.go`. Schnorr hashes the message with SHA-256 before it enters MiMC (`schnorr.go`, `challenge`). The `plonkfri` setup hashes with SHA-256 (`setup.go`). |
| Value bit width | `DefaultMaxBits = 64` (`crypto/params/params.go`). |
| Trusted setup | Groth16 needs a circuit-specific trusted setup. KZG-based PLONK needs a structured reference string. The backend can create one with gnark's `unsafekzg` when none is supplied. Its comment calls this a test-only path (`backend.go`). `plonkfri` is transparent (no trusted setup). |
| Review status | The `plonkfri` package says it is research code that has not been externally reviewed (`crypto/internal/plonkfri/bn254/doc.go`). |

Security assumptions (literature): Groth16 and KZG-PLONK rest on pairing-based knowledge-of-exponent style assumptions and on the setup being honest. PLONK-FRI rests on hash and Reed-Solomon proximity assumptions. Post-quantum status (literature): Groth16 and KZG-PLONK are not PQ-safe. The Jubjub and Baby Jubjub Schnorr signatures and value commitments are not PQ-safe.
The driver is pre-release; the set of shipped proof systems is not decided.

## Identity services

Identity code lives in `token/services/identity`.

### X.509 identities

| Item | Value |
|------|-------|
| Owning package | `token/services/identity/x509` (`.../x509/crypto` for the key and signature code). |
| Signature schemes | ECDSA and ML-DSA (FIPS 204). The algorithm follows the certificate public key (`.../x509/crypto/deserializer.go`). See also [Identity Service](../services/identity.md). |
| ECDSA parameters | Key generation: P-256 (default) and P-384 (`ecdsaKeyGenerator` entries in `.../x509/crypto/csp/csp.go`). The verifier accepts low-S signatures with P-224, P-256, P-384 and P-521 half-orders (`curveHalfOrders` in `.../x509/crypto/ecdsa.go`). The verifier hashes the message with SHA-256 whatever the curve (`.../x509/crypto/ecdsa.go`, `sha256.New`). P-224 and P-521 are verify-only: key generation offers only P-256 and P-384. |
| ML-DSA parameters | ML-DSA-44, ML-DSA-65 and ML-DSA-87 key generation (`mldsaKeyGenerator` entries in `.../x509/crypto/csp/csp.go`). Pure ML-DSA over the full message, no context (`.../x509/crypto/mldsa.go`, `mldsa.Verify(pk, message, sigma, nil)`). Implemented by Go's `crypto/mldsa`. |
| Hashes | SHA-256, SHA-384, SHA3-256 and SHA3-384 hashers (`hasher` entries in `.../x509/crypto/csp/csp.go`). |
| Security assumptions (literature) | ECDSA: DL in the elliptic-curve group. ML-DSA: module-lattice problems (Module-LWE and Module-SIS). |
| Post-quantum status (literature) | ECDSA: not PQ-safe. ML-DSA: PQ-safe, NIST FIPS 204. ECDSA and ML-DSA identities can coexist in one deployment. |

### Idemix and Idemix pseudonyms

| Item | Value |
|------|-------|
| Owning packages | `token/services/identity/idemix` (key manager, deserializer) and `token/services/identity/idemix/crypto` (curve selection, audit info). `token/services/identity/idemixnym` and `.../idemixnym/nym` wrap an Idemix identity with a pseudonym derived from the enrollment ID. |
| Library | `IBM/idemix` v0.4.0 and `IBM/mathlib` v0.4.0. |
| Schemes | The legacy dlog scheme and the Aries (BBS+) scheme. `IBM/idemix` picks the scheme from the key material (`idemix@v0.4.0/README.md`, "Behavior notes"). Panurus selects Aries when the curve is `BLS12_381_BBS_GURVY` or `BLS12_381_BBS_GURVY_FAST_RNG` (the curve switch in `.../idemix/crypto/bccsp.go`). |
| Curves accepted by Panurus | `BN254`, `BLS12_377_GURVY`, `FP256BN_AMCL`, `FP256BN_AMCL_MIRACL`, `BLS12_381_BBS_GURVY`, `BLS12_381_BBS_GURVY_FAST_RNG`. `BLS12_381_BBS` is rewritten to `BLS12_381_BBS_GURVY` (the same switch). Any other ID is rejected. |
| Pseudonym SKI | SHA-256 of the pseudonym public key (`.../idemix/crypto/ski.go`). |
| Security assumptions (literature) | Aries/BBS+: the BBS+ signature is usually analyzed under a q-type strong-Diffie-Hellman (q-SDH) assumption in the pairing groups, with Fiat-Shamir proofs. Legacy dlog scheme: no assumption is stated in the `IBM/idemix` v0.4.0 sources or README. Not verified. |
| Post-quantum status (literature) | Not PQ-safe for unforgeability: Shor's algorithm breaks DL and q-SDH in the pairing groups. Whether unlinkability of past presentations survives is not verified. `IBM/idemix` v0.4.0 makes no post-quantum claim. |
| Curve security | `BN254` and `FP256BN_AMCL*` are BN curves with reduced margins after TNFS. `BLS12_381_BBS_GURVY` is preferred. |

### Boolean policy

| Item | Value |
|------|-------|
| Owning package | `token/services/identity/boolpolicy` |
| Primitives | None of its own. The package imports no signature, hash or curve library (only `encoding/asn1` and Panurus identity packages). `PolicyVerifier.Verify` evaluates a boolean expression over the verifiers of the component identities, so its strength is that of the components. |

### HTLC (interop) and multisig

| Service | Primitives | Owning package |
|---------|------------|----------------|
| HTLC scripts | A hash lock: any `crypto.Hash` that the Go binary registers and `HashInfo.Validate` accepts (`HashFunc.Available()`). The default is SHA-256 (`token/services/interop/htlc/transaction.go:187`). The image is hex- or base64-encoded. Signatures come from the sender and recipient identities. | `token/services/interop/htlc`, `token/services/identity/interop/htlc` |
| Multisig identity | No own primitive. It verifies the signature of each member identity, so its strength is that of the members (`token/services/identity/multisig/sig.go`). | `token/services/identity/multisig` |

A hash lock rests on pre-image resistance of the hash. **(literature)** Grover's algorithm halves the security level of a pre-image search. SHA-256 keeps a margin that is usually considered acceptable.
The binding of an HTLC to a deadline depends on clocks (see [HTLC Deadlines and Clock Synchronisation](htlc_deadline_clock_assumptions.md)).

## Other standard-library and `x/crypto` use

CBOMkit detects the following, so they appear in the CBOM built by `bom.yml`:

| Use | Packages | Where |
|-----|----------|-------|
| SHA-256 hashing (identifiers, keys, [store integrity](store_integrity_verification.md), transcript) | `crypto/sha256` | Many packages, for example `token/services/utils`, `token/services/network/common/rws/keys`, `token/services/storage/db/sql/dbpool`. |
| Random numbers | `crypto/rand` | For example `token/services/ttx`, `token/services/nfttx`, `.../crypto/upgrade`. |
| ChaCha20 stream cipher | `golang.org/x/crypto/chacha20` | `token/core/common/crypto/rng/rng.go` (fast RNG). |
| SHA-3 | `golang.org/x/crypto/sha3` | `token/services/identity/x509/crypto/csp/csp.go`. |
| ECDSA, ML-DSA, X.509 | `crypto/ecdsa`, `crypto/mldsa`, `crypto/x509` | `token/services/identity/x509`. `crypto/x509` is not recognized by CBOMkit. |

The network backends (Fabric, Chaguar) bring their own cryptography, for example endorsement signatures in `token/services/network/chaguar/endorsement`. This page does not inventory them.

## Open points

* No hand-written CBOM fragment exists yet for `IBM/mathlib`, `IBM/idemix` and `consensys/gnark-crypto`. The tracking issue is [panurus-labs#8](https://github.com/LFDT-Panurus/panurus-labs/issues/8).
