# Same-Owner Signature (ZKAT-DLOG NOGH)

A transfer action of the `zkatdlognogh` driver normally needs one owner signature for each input.
If all inputs have the same `idemixnym` owner, the owner can sign once for all of them.

The feature is optional. By default each input owner signs.
The owner signs once only if the transfer asks for it (`token.WithSameOwnerSignature()`) and the
driver supports it. Today only `zkatdlognogh` supports it. The public parameters do not gate it:
validators accept it on every `zkatdlognogh` network.
Enable it only if the identity issuer computes the enrollment IDs as hashes of some input.
The combined owner is sound only if the user cannot choose the committed enrollment ID. Idemix
hashes the enrollment ID again before it commits to it (see [Idea](#idea)).
The contracts (`SignatureAttribute`, `SignerDeriver`, `OwnerSignersResolver`, `SignedAction`) live in
package `token/driver/sameowner`.

## Idea

An `idemixnym` owner is the NymEID: a Pedersen commitment to the enrollment ID (EID), with
no secret key term: $N_i = H_{eid}^{eid} \cdot H_{rand}^{r_i}$.

The committed value $eid$ is not the raw enrollment ID string. It is a hash of the enrollment ID
mapped to the scalar field $\mathbb{Z}_q$:

- BBS (aries) idemix, for example BLS12-381: $eid = \mathrm{FrFromOKM}(\text{enrollmentID})$, which is
  BLAKE2b-384 reduced to $\mathbb{Z}_q$ (`bbs.FrFromOKM` in `github.com/IBM/idemix`).
- Amcl (dlog) idemix, BN254: $eid = \text{curve.HashToZr}(\text{enrollmentID})$.

The credential attribute, the signing proof, and the audit all use the same hash. Two NymEIDs
commit to the same $eid$ if and only if their enrollment IDs are equal, up to hash collisions.
`TestNymEIDCommitsToHashOfEnrollmentID` and `TestNymEIDAttributeBindsEnrollmentID` check this.

An idemix nym signature for a NymEID $N$ has two parts:

- A credential proof with a fresh pseudonym $Nym = H_{sk}^{sk} \cdot H_{rand}^{s}$. It shows that
  the signer has a credential for $sk$ and $eid$, and that $N$ opens to that $eid$
  (a Schnorr proof of the opening of $N$).
- A signature of the message under $Nym$.

For the inputs $N_0, \dots, N_{n-1}$ of an action, both sender and validator compute the
combined owner:

$$C = \sum_i \lambda_i N_i, \qquad \lambda_i = H(\text{domain}, n, N_0, \dots, N_{n-1}, \text{bind}, i) \text{ for } i \ge 1, \qquad \lambda_0 = 1 - \sum_{i \ge 1} \lambda_i$$

`bind` encodes the IDs of the spent tokens (`transfer.SameOwnerBinding`).
If all $N_i$ commit to the same EID, $C$ commits to it too, with randomness $\sum_i \lambda_i r_i$.
The owner knows this opening and produces one idemix nym signature for $C$: the same proof as
for one input, with $C$ in place of $N$. There is no new proof, and the pseudonyms of the
inputs are not combined.
The validator verifies that signature against $C$ with the usual nym verifier.

The prover cannot choose the weights.
So a signature for $C$ does not exist unless all $N_i$ commit to the signer's EID.
This holds also for a party that knows all the openings, such as an auditor.

The check is on the EID, not on the secret key. Two credentials with the same EID and
different secret keys (for example after a re-enrollment) can sign for $C$. This is the
ownership rule of `idemixnym` for one input too. The signing credential must have the
revocation handle of the first input, because the reference audit info of $C$ takes it from
that input. The node tries each local credential until one derives the signer.
One signature per input is stricter: it needs the credential of every input.

## Wire format and flags

| Item | Where | Meaning |
|---|---|---|
| `same_owner_signature` (bool, field 7) | `TransferAction` proto | The action is signed once by the combined owner. |
| `owner_signers` (field 5) | `TransferMetadata` proto | If not empty, replaces the input senders as the owner identities that sign. It carries $C$ (typed `idemixnym`) and the reference audit info the owner's key manager needs to sign for $C$. |
| `sameowner.SignatureAttribute` (`panurus.same-owner-signature`) | `TransferOptions.Attributes` | The sender asks for a same-owner signature if the value is the bool `true`. Set it with `token.WithSameOwnerSignature()`. Drivers that do not support it ignore it. |

## Rules

- Sender (`TransferService.addSameOwnerSignature`): it sets the flag only if the options ask for it,
  there are at least two inputs, and the owners can be combined.
  Otherwise each input owner signs as before.
- Validator (`verifyTransferSameOwnerSignature`): it requires at least two inputs, and all inputs
  owned by `idemixnym` identities. It consumes exactly one signature.
  The redeem issuer signature is still required.
- Metadata (`TransferMetadata.Match`): `OwnerSigners` must be non-empty exactly when the action
  carries the flag (`sameowner.SignedAction`). Filtered metadata (`Request.FilterMetadataBy`)
  keeps `OwnerSigners`. Their audit info stays only for parties that also see the senders.
- Multiple idemix issuer keys: the validator accepts the signature if one issuer key verifies it
  for $C$. Keys that give another $C$ (another curve) are skipped, because the signature is
  registered under the first $C$.

## Signature generation

The combined owner $C$ is a new identity: no wallet has a registered signer for it.
`ttx` derives the signer when it collects the signatures (`CollectEndorsementsView`):

1. It tries the usual paths: multisig, policy, external wallet, local signer.
2. If none applies, and the request metadata lists the signer in `OwnerSigners` with an audit
   info, `Request.OwnerSignerAuditInfo` checks the signer against the transfer action.
   The transfer service (`sameowner.OwnerSignersResolver`) recomputes $C$ from the action alone, as
   the validator does. The metadata can come from another party, so `ttx` fails if the signer is
   not $C$. Then it calls `SignatureService.DeriveSigner(identity, auditInfo)`.
3. The identity provider asks each local key manager of the identity type. The `idemixnym` key
   manager first checks that the audit info carries its enrollment ID. Then it runs
   `KeyManager.Identity(auditInfo)` and returns the signer only if the new identity is exactly $C$.
   Remote wallets do not derive signers.
4. `ttx` signs locally with the derived signer. The signer is not registered, so $C$ stays
   unknown to `IsMe` and `GetSigner`.
5. If no local key manager derives the signer, `ttx` falls back to a remote signature request.

Other nodes: when a node other than the owner's collects the signatures (for example in a swap),
`Request.BindActionsFrom` binds the `OwnerSigners` of the counterparty's transfers to that
counterparty, so the request for $C$ reaches the owner's node. On that node, `EndorseView` adds
each owner signer that `deriveOwnerSigner` can derive to its required signers, checks it against
the transfer action as above, and signs with the derived signer. This needs the audit info of $C$
in the filtered metadata, which the owner's node gets when it receives an output.

## Privacy

The signature shows that all inputs have the same owner.
Spending the tokens in one action already suggests it, but other parties could co-sign it.
For this reason the sender must ask for the feature.

Filtered metadata keeps `OwnerSigners` for every party, with the audit info only for parties that
also see the senders. `TransferMetadata.Match` needs the list to check the action. The action
carries the same-owner flag on the ledger, so the metadata discloses nothing new.

If the owners cannot be combined (different enrollment IDs, invalid audit info), the transfer
service logs a warning and each input owner signs.

## Cost

Verification needs one nym signature check plus one n-term multi-exponentiation in G1, instead of
n nym signature checks. Each saved idemix signature is about 1.4–1.8 KB.
`BenchmarkCombinedVerify` (`token/services/identity/idemixnym`) measures the validator cost.
With 32 inputs, it goes from about 125 ms to about 8 ms (BLS12-381 BBS) and from about 74 ms
to about 4 ms (BN254), on one local machine.

## Tests

The integration test `TestAll` (`integration/token/fungible/tests.go`) issues two tokens to one
owner and spends both in one transfer with the option set. The transfer view (`Transfer.SameOwnerSignature`)
checks, for `zkatdlognogh`, that the action lists one owner signer.
