# ZK-ATDLOG Fiat-Shamir Transcripts

The ZK-ATDLOG (`zkatdlog/nogh/v1`) driver proves issue and transfer actions with several
zero-knowledge proofs: `TypeAndSum` (transfer), `SameType` (issue), and one range proof per
output, either a Bulletproof (`crypto/rp/bulletproof`) or a CSP (`crypto/rp/csp`) range proof,
selected per public-parameters set via `rp.ProofType`. All of them are made non-interactive with
the Fiat-Shamir transform: every verifier challenge is derived by hashing the statement and the
prover's prior messages.

This page describes how those transcripts are seeded, composed and passed between protocols, the
exact absorb/squeeze order each protocol follows, and the rules a new protocol must follow.

## Why composition matters

A Fiat-Shamir challenge is only as binding as what it is hashed from. Two properties are needed:

* **Within a protocol**, every challenge must depend on the full transcript so far: the statement
  and every earlier prover message. A challenge derived from a subset lets a cheating prover choose
  the rest after seeing it.
* **Across protocols**, a sub-proof must be bound to its context: the public parameters, the
  action it belongs to, and the proof that invokes it. A sub-protocol that seeds its own transcript
  produces a proof that verifies anywhere its own statement holds, so it can be moved into another
  context (another action, another proof type, parameters with the same generators).

Before [#2818](https://github.com/LFDT-Panurus/panurus/issues/2818), each sub-protocol seeded its
own transcript, so only the first property held. Now every transcript descends from one root bound
to the public parameters and the action's statement.

## The transcript API

The transcript lives in the driver-neutral package `token/core/common/crypto/fiatshamir`
(`zkatdlog/nogh/v1/crypto/common.Transcript` is an alias kept for existing code). It is a running
hash state. Its hash suite (`token/core/common/crypto/hashsuite`) is fixed by the root and copied by
clones. The zkatdlog driver takes it from `PublicParams.HashSuite()` ([Hash Agility](../drivers/dlogwogh-hash-agility.md)):

| Function | Purpose |
|---|---|
| `NewSystemTranscript(curve, ppHash, suite)` | The only way to seed a transcript: starts from the domain `"panurus-fs-v1"` and absorbs the public-parameters hash. A nil suite selects SHA2-256. |
| `AbsorbLabeled(label, parts...)` | Absorbs a label and its parts as one message, each length-prefixed, so different inputs never encode to the same message. Used for labels and statements. |
| `Absorb(msg)` | Absorbs one message. Used for per-round prover messages at fixed positions. |
| `Squeeze()` | Derives a challenge from the state and absorbs it, so consecutive challenges differ. It fails with `ErrUnseededTranscript` on a transcript not created by `NewSystemTranscript` (or cloned from one), such as the zero value. |
| `Clone()`, `CloneWithIndex(label, i)` | An independent copy, optionally with an index absorbed. Only for sibling proofs that cannot be given separate fresh roots (see `RangeCorrectness` below). |
| `Uint32`, `Uint64`, `G1Bytes` | Fixed encodings for transcript parts. |

The public-parameters hash is `setup.PublicParams.ZKHash()`. It covers only the components of the
public parameters that the proofs use: the curve, the Pedersen generators and the range-proof
parameters (generators, `P`, `Q`, bit length, number of rounds). Because the root binds it, these
components are bound without being absorbed again. It is digested with the hash that `HashID`
selects, so it also follows a hash switch.

The other components (issuers, auditors, idemix issuer keys, quantity precision, `ExtraData`) are
not covered. Changing them, for example rotating an issuer, does not invalidate proofs. So
`ZKHash()` is not the hash of the published parameters that
`PublicParamsManager.PublicParamsHash()` returns. It is computed from the fields on every
call, so parameters loaded from bytes and the same parameters built in memory give the same value.

## Roles

```
NewSystemTranscript(curve, ppHash, suite)             system root
  └─ action helper: newTransferTranscript / newIssueTranscript    action context
       ├─ fresh root ─► TypeAndSum or SameType          protocol (top-level NIZK)
       └─ fresh root ─► RangeCorrectness
                          └─ CloneWithIndex("output", i) ─► range proof i   protocol
                                                              └─► IPA / inner CSP   sub-protocol
```

* **System root.** `NewSystemTranscript` seeds every transcript. A standalone protocol (for
  example, a range proof used on its own, or in a test) is given a plain system root.
* **Action transcripts.** An action is an aggregator: its payload bundles several NIZKs. The
  transfer and issue code calls its helper once per NIZK, so each gets a fresh root that also
  carries the action's context:
  * `newTransferTranscript`: `("action", "zkatdlog/transfer", proofType)`, `("inputs", ...)`,
    `("outputs", ...)`.
  * `newIssueTranscript`: `("action", "zkatdlog/issue", proofType)`, `("tokens", ...)`.

  The NIZKs are siblings: none continues another's transcript, so they can run in any order or in
  parallel, yet each is bound to the whole action. The helpers reject nil commitments.
* **Protocols** (`TypeAndSum`, `SameType`, the range proofs) never create a transcript. They
  receive one through `WithTranscript(tr)`, absorb their versioned label and statement before any
  prover message, and fail with `fiatshamir.ErrMissingTranscript` if none was given.
* **Sub-protocols** (the Bulletproof IPA, the inner CSP argument) continue the transcript of the
  protocol that invokes them, after absorbing their own label.

`RangeCorrectness` holds one range proof per output. It receives one fresh root and, in its
dispatch loop, gives output `i` the clone `root.CloneWithIndex("output", i)`; it never absorbs into
the root itself. The index pins each range proof to its position, and the clones keep the range
proofs independent, so the executor can still prove and verify them in parallel.

## Absorb order per protocol

Each protocol absorbs, in order, into the transcript it was given. Prover and verifier share the
statement-absorbing helper, so their transcripts cannot diverge. Parts that come from the public
parameters are left out where noted: the root's pp hash binds them.

### TypeAndSum (`transfer/typeandsum.go`)

1. `("TypeAndSum-v1")`, `("inputs", inputs...)`, `("outputs", outputs...)`. The Pedersen
   generators are left out (pp hash).
2. `("commitment-to-type", CommitmentToType)`, `("commitments", input commitments..., type
   commitment, sum commitment)`, then squeeze the challenge.

### SameType (`issue/sametype.go`)

1. `("SameType-v1", CommitmentToType)`. The Pedersen generators are left out (pp hash); the issued
   tokens are not part of its relation and are bound by the issue root.
2. `("commitment", commitment)`, then squeeze the challenge.

### Bulletproof range proof (`crypto/rp/bulletproof/rp.go`)

1. `("Bulletproof-RangeProof-v1", bitLength, P, Q, V)`. The commitment generators and the left and
   right generators are left out (pp hash).
2. `C`, `D`; squeeze `y`, then `z`.
3. `T1`, `T2`; squeeze `x`.
4. The IPA continues the same transcript: `("IPA-v1")`, its generator basis, `Q` and folded
   commitment, its inner product; squeeze its first challenge. Each folding round absorbs
   `(L_i, R_i)` before squeezing that round's challenge.

### CSP range proof (`crypto/rp/csp/rp.go`, `csp.go`)

1. `("CSPRange-v1", numberOfBits, V)`. The generators are left out (pp hash).
2. The proof-of-knowledge commitment `A`; squeeze `e`.
3. `pComm`; squeeze `eta`, then `c`.
4. `u`; squeeze `gamma`.
5. `sComm`, `sVal`; squeeze `rho`.
6. The inner CSP continues the same transcript: `("CSP-v1", generatorCount)`, its commitment, its
   linear form, its value; each round absorbs its cross terms (`left`, `right`, `vLeft`, `vRight`)
   before squeezing that round's challenge.

## What this binds

* A proof only verifies under the public parameters it was produced for, even against parameters
  with the same generators (they hash differently).
* A NIZK cannot be moved to another action: the action's statement is in its root. This covers
  moving an issue's range proofs into a transfer, and a range proof into another transfer with the
  same output commitment.
* A proof cannot be presented as the other range-proof type: the proof type is in the action root.
  This matters for a 1-input/1-output transfer, whose proof carries no range proof and so has the
  same byte layout for both types.
* Range proofs cannot be swapped between outputs: the output index is absorbed into each clone.
* A sub-proof (IPA, inner CSP) cannot be spliced from another proof: it continues its protocol's
  transcript.

Proofs produced before this scheme do not verify; see the regression test
`TestPreFiatShamirProofsAreRejected` (`zkatdlog/nogh/v1/regression`).

## Adding or changing a protocol

1. Take the transcript from the caller: a `WithTranscript(tr)` builder, or a constructor parameter
   for a new protocol. Fail with `fiatshamir.ErrMissingTranscript` if it is nil. Never seed a
   transcript inside a protocol, and never fall back to one.
2. Before any prover message, absorb a unique, versioned label and the full statement with
   `AbsorbLabeled`, in one helper shared by prover and verifier.
3. If the statement has parts that come from the public parameters (generators, for example), you
   may leave them out, but name them in a comment where the statement is absorbed.
4. Absorb each prover message before squeezing the challenge that depends on it.
5. Pass the same transcript to any sub-protocol; the sub-protocol absorbs its own label first.
6. If your protocol bundles several NIZKs, give each a fresh root from your context helper. Use
   `CloneWithIndex` only where fresh roots are not possible, absorb a distinguishing index into each
   clone, and do not use the original afterwards.
7. Changing any absorbed value or its order changes the proof format: regenerate the regression
   vectors (`zkatdlog/nogh/v1/regression/testdata/zero/generator`).

## See also

* [Public Parameters Lifecycle](../public_parameters.md)
* [ZK-ATDLOG Testing Architecture](../drivers/benchmark/core/dlognogh/dlognogh_architecture.md)
