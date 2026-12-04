# ZKAT-DLOG Hash Agility

The ZKAT-DLOG driver can switch the Fiat-Shamir hash from SHA2-256 to SHA3-256.
The public parameters (PP) select the hash.
See also [Public Parameters](dlogwogh.md#4-public-parameters) and [Public Parameters Lifecycle](../public_parameters.md).

## Hash selection

`PublicParams.HashID` names the hash.

| `HashID` | Hash |
| :--- | :--- |
| unset (0) | SHA2-256 |
| `HASH_ID_SHA2_256` | SHA2-256 |
| `HASH_ID_SHA3_256` | SHA3-256 |

Any other value is rejected by `PublicParams.Validate` and by deserialization.
Deserialization rejects an unknown ID too, so loaded parameters never carry one. Provers and verifiers do not re-check the ID.
An unset `HashID` keeps the serialization of existing PP unchanged.
`HASH_ID_SHA2_256` is serialized as unset, so both forms give the same PP bytes and hash.
After you change `HashID` in memory, call `Validate`.

The hash covers:
- The blinding factor `y = H(type, value, r)` of new tokens (see [Blinding factor hash](#blinding-factor-hash)).
- Every Fiat-Shamir transcript of the driver: the issue and transfer code creates each root with `fiatshamir.NewSystemTranscript(curve, ppHash, pp.HashSuite())`, and every proof and sub-protocol continues that root ([Fiat-Shamir Transcripts](../security/dlognogh_range_proof_transcripts.md)).

The suites live in the driver-neutral package `token/core/common/crypto/hashsuite`.
The driver package `zkatdlog/nogh/v1/crypto/hashsuite` maps a `HashID` to a suite (`FromID`, `Canonical`).

## What stays SHA2-256

These are not switched. They are frozen to SHA2-256 forever.

| Item | Reason |
| :--- | :--- |
| Type embedding (`HashToZr` of the token type) | Old and new tokens must share one type scalar. Mixed transactions need this. It is a public, deterministic map, not a Fiat-Shamir challenge. |
| Pedersen and range-proof generators | They are stored in the PP. Old commitments keep their bases. |

## Blinding factor hash

A reader re-derives `y` from the stored randomness `r` without the PP. So the metadata records the hash.
`TokenMetadata.hash_id` is set from the PP when the metadata is created (`GetTokensWithWitness`).
It is read back from the metadata, never from the current PP.

- Unset means SHA2-256. Metadata written before this field keep their meaning.
- It is written in `HASHED` mode only. A `hash_id` in `DIRECT` mode is rejected.
- An unknown `hash_id` is rejected on read and on write.
- Spending an old token keeps its input metadata on the old hash. The new outputs record the hash of the current PP.

Tests: `TestMetadataRecordsHash`, `TestMetadataMixedHashes`, `TestMetadataHashIDOnTheWire` (`token`), `FuzzMetadataDeserialize`, and the sender test in `transfer`.

## Upgrade procedure

1. Take the current PP.
2. Build a new PP with the same generators, range-proof parameters, issuers and auditors.
3. Set `HashID = HASH_ID_SHA3_256`.
4. Deploy it through the normal PP update ([Dynamic Updates](../public_parameters.md#dynamic-updates-and-synchronization)).

After the update:
- Old tokens stay spendable.
- A transaction may spend inputs created under SHA2-256 and prove under SHA3-256 (mixed transaction).
- Each transaction is validated with the PP in force. Old proofs verify only under the old PP.

## Rollout

Nodes that predate this field ignore `hash_id` and keep verifying with SHA2-256.
Upgrade every validator before you publish a PP with `HASH_ID_SHA3_256`.
Otherwise peers disagree on the validity of the same transaction.
Wallets and auditors that predate `TokenMetadata.hash_id` also ignore it. They derive `y` with SHA2-256 and cannot open tokens created under SHA3-256. Upgrade them first too.

## Downgrade protection

The verifier takes the hash from the PP. It never reads the hash from the proof.
A proof made under one hash fails under a PP that names the other hash.
Tests: `TestTransferHashAgility` (`transfer`), `TestIssueHashAgility` (`issue`), for both range-proof types.

## Open caveat

Nothing forbids a PP update from going back from SHA3-256 to SHA2-256.
`TMSProvider.Update` only compares the digest of the new PP with the current one.
No hook compares the old and the new PP.
Operators must not publish a PP with a weaker `HashID` than the current one.

## Identity hash

`PublicParams.ZKHash`, which seeds every transcript root, is digested with the hash selected by `HashID`.
An unset `HashID` and `HASH_ID_SHA2_256` give the same value.

`PublicParams.ComputeHash` digests the serialized PP with the hash selected by `HashID`.
An unset `HashID` gives the SHA2-256 digest, so the identity of existing PP is unchanged.
A PP that selects SHA3-256 has different bytes and a SHA3-256 identity.
