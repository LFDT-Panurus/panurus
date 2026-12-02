# Same-Owner Signature (ZKAT-DLOG NOGH)

A transfer action of the `zkatdlognogh` driver normally needs one owner signature for each input.
If all inputs have the same `idemixnym` owner, the owner can sign once for all of them.

The feature is optional. By default each input owner signs.
The owner signs once only if the transfer asks for it (`token.WithSameOwnerSignature()`) and the
driver supports it. Today only `zkatdlognogh` supports it, and only if its public parameters enable it.
New public parameters (`setup.NewWith`, `tokengen gen`) enable it by default. Public parameters
generated before this change, and `tokengen update` of them, keep it disabled.

## Idea

An `idemixnym` owner is a Pedersen commitment to the enrollment ID (EID):
$N_i = H_{eid}^{eid} \cdot H_{rand}^{r_i}$.

For the inputs $N_0, \dots, N_{n-1}$ of an action, both sender and validator compute the
combined owner:

$$C = \sum_i \lambda_i N_i, \qquad \lambda_i = H(\text{domain}, n, N_0, \dots, N_{n-1}, \text{bind}, i) \text{ for } i \ge 1, \qquad \lambda_0 = 1 - \sum_{i \ge 1} \lambda_i$$

`bind` encodes the IDs of the spent tokens (`transfer.SameOwnerBinding`).
If all $N_i$ commit to the same EID, $C$ commits to it too, with randomness $\sum_i \lambda_i r_i$.
The owner knows this opening and produces one idemix nym signature for $C$.
The validator verifies that signature against $C$ with the usual nym verifier.

The prover cannot choose the weights.
So a signature for $C$ does not exist unless all $N_i$ commit to the signer's EID.
This holds also for a party that knows all the openings, such as an auditor.

## Wire format and flags

| Item | Where | Meaning |
|---|---|---|
| `same_owner_signature` (bool, field 7) | `TransferAction` proto | The action is signed once by the combined owner. |
| `owner_signers` (field 5) | `TransferMetadata` proto | If not empty, replaces the input senders as the owner identities that sign. It carries $C$ (typed `idemixnym`) and the reference audit info the owner's key manager needs to sign for $C$. |
| `panurus.nogh.v1.same-owner-signature` | `PublicParams.Metadata` | If the value is `true` (surrounding white space is ignored), validators accept actions with the flag. With any other value, or without the key, validators reject them. `setup.NewWith` sets it to `true`. To disable it, override it, for example with `tokengen gen ... -x panurus.nogh.v1.same-owner-signature=<file containing false>`. |
| `driver.SameOwnerSignatureAttribute` (`panurus.same-owner-signature`) | `TransferOptions.Attributes` | The sender asks for a same-owner signature if the value is the bool `true`. Set it with `token.WithSameOwnerSignature()`. Drivers that do not support it ignore it. |

## Rules

- Sender (`TransferService.addSameOwnerSignature`): it sets the flag only if the public parameters
  enable it, the options ask for it, there are at least two inputs, and the owners can be combined.
  Otherwise each input owner signs as before.
- Validator (`verifyTransferSameOwnerSignature`): it requires the public parameters flag, at least
  two inputs, and all inputs owned by `idemixnym` identities. It consumes exactly one signature.
  The redeem issuer signature is still required.
- Metadata (`TransferMetadata.Match`): `OwnerSigners` must be non-empty exactly when the action
  carries the flag (`driver.SameOwnerSignedAction`). Filtered metadata (`Request.FilterMetadataBy`)
  keeps `OwnerSigners`. Their audit info stays only for parties that also see the senders.
- Multiple idemix issuer keys: the validator accepts the signature if one issuer key verifies it
  for $C$ computed on that key's curve.

## Signature generation

The combined owner $C$ is a new identity: no wallet has a registered signer for it.
`ttx` derives the signer when it collects the signatures (`CollectEndorsementsView`):

1. It tries the usual paths: multisig, policy, external wallet, local signer.
2. If none applies, and the request metadata lists the signer in `OwnerSigners` with an audit
   info, `Request.OwnerSignerAuditInfo` checks the signer against the transfer action.
   The transfer service (`driver.OwnerSignersResolver`) recomputes $C$ from the action alone, as
   the validator does. The metadata can come from another party, so `ttx` fails if the signer is
   not $C$. Then it calls `SignatureService.DeriveSigner(identity, auditInfo)`.
3. The identity provider asks each local key manager of the identity type. The `idemixnym` key
   manager first checks that the audit info carries its enrollment ID. Then it runs
   `KeyManager.Identity(auditInfo)` and returns the signer only if the new identity is exactly $C$.
   Remote wallets do not derive signers.
4. `ttx` signs locally with the derived signer. The signer is not registered, so $C$ stays
   unknown to `IsMe` and `GetSigner`.
5. If no local key manager derives the signer, `ttx` falls back to a remote signature request.

Limitation ([#2912](https://github.com/LFDT-Panurus/panurus/issues/2912)): the signer is derived only on the node that collects the signatures.
Flows where another node collects them (for example swaps) cannot route the request for $C$ to
the owner's node yet: `Request.bindTransferTo` does not bind `OwnerSigners`, and the responder
does not derive the signer. If the sender asks for the same-owner signature in such a flow, the
transaction fails. Without the option, these flows keep working with one signature per input.

## Privacy

The signature shows that all inputs have the same owner.
Spending the tokens in one action already suggests it, but other parties could co-sign it.
For this reason the sender must ask for the feature.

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
