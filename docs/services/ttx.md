# Token Transaction (TTX) Service

The **Token Transaction (TTX) Service** is the primary orchestration component of Panurus. it provides a high-level API and a set of [Fabric Smart Client (FSC)](https://github.com/hyperledger-labs/fabric-smart-client) Views to help developers assemble, sign, and commit token transactions in a backend-agnostic manner.

The TTX service is designed with a **dependency injection pattern** (located in `internal/token/services/ttx/dep`), which decouples the transaction orchestration logic from the underlying infrastructure providers like the Network Service, TMS Provider, and Storage Service.

## Transaction Lifecycle

The lifecycle of a token transaction typically involves the following stages, coordinated by the TTX service:

```mermaid
sequenceDiagram
    autonumber

    box darkgreen Panurus Stack
        participant Initiator
        participant Recipient
        participant Auditor
        participant Network as Network Service
    end
    participant Ledger as DLT / Ledger

    Note over Initiator: 1. Request Identities (with nonce/signature attestation)
    Initiator->>+Recipient: RequestRecipientIdentityView (includes Nonce)
    Recipient-->>-Initiator: RecipientResponse (Identity + Audit Info + Signature)

    Note over Initiator: 2. Assemble Request
    Initiator->>Initiator: Issue / Transfer / Redeem operations

    Note over Initiator: 3. Collect Endorsements
    Initiator->>Initiator: Sign locally
    Initiator->>+Recipient: Request Signatures (for spent tokens)
    Recipient-->>-Initiator: Signature
    Initiator->>+Auditor: AuditApproveView
    Auditor-->>-Initiator: Auditor Signature
    Initiator->>+Network: RequestApproval (DLT Endorsement)
    Network-->>-Initiator: Endorsed Envelope

    Note over Initiator: 4. Distribution & Ordering
    Initiator->>Recipient: Distribute Transaction Metadata
    Initiator->>+Network: Broadcast Transaction
    Network->>+Ledger: Submit to Orderer
    Ledger-->>-Network: Transaction Committed

    Note over Initiator: 5. Finality Tracking
    Initiator->>+Network: Listen for Finality
    Network-->>-Initiator: Notify Finality
```

## Transaction Creation

Transactions are instantiated via the `ttx.NewTransaction` function. A transaction is anchored to a specific **Token Management System (TMS) ID**, which defines the network, channel, and namespace for the transaction.

When a transaction is created, it:
*   Initializes a new `token.Request` via the TMS.
*   Assigns a unique Transaction ID.
*   Registers a cleanup hook in the FSC view context to ensure resources (like locked tokens) are released if the transaction fails.

## Responder Threat Model

TTX responder views cross a network trust boundary. A remote initiator can control envelope bytes, transaction encodings, TMS and wallet identifiers, recipient and composite-identity structures, signature requests, spend requests, and the timing or omission of protocol messages. Responders must treat all of these inputs as hostile.

The assets protected at this boundary are:

- service availability, including freedom from panics and disproportionate parsing work;
- token-owner, auditor, and node signing capabilities;
- recipient identities, audit information, and other response data;
- local transaction, wallet, signer, and endpoint-binding state.

Responder processing follows four security requirements:

1. Validate message type, encoding, structure, and protocol state before using nested fields.
2. Authenticate the party or identity authorized for an operation before releasing signatures or recipient data.
3. Validate the complete structure before mutating local state, and bind acknowledgements to the transaction that was reviewed.
4. Return errors for malformed or inconsistent input instead of panicking.

TMS implementations, token drivers, local wallets, and configured infrastructure services are trusted. Application code remains responsible for business-policy decisions, such as confirming that a multisig or policy spend transaction consumes exactly the token named in the earlier request. Applications also control which callers can invoke responder views and which local wallets those callers may select.

The complete boundary inventory and security goals are in the [TTX Responder Threat Model](ttx/ttx_responder_security.md).

## Identity Management

To issue or transfer tokens, the initiator must acquire the recipient's identity. The TTX service provides interactive protocols for this purpose.

### Requesting Recipient Identities
The `RequestRecipientIdentityView` allows an initiator to request a fresh recipient identity from a counterparty. This process ensures that:
*   The recipient generates a fresh pseudonym (e.g., an Idemix pseudonym) to preserve privacy.
*   The initiator receives the necessary audit information to verify the identity's validity against the TMS public parameters.
*   Both parties update their local `IdentityInfo` stores to map the new identity to the correct FSC node.

### Recipient Protocol Flows (`recipients.go`)

The recipient identity protocols are implemented in `token/services/ttx/recipients.go`. The diagrams below document the on-wire messages exchanged by the initiator and responder views.
`RecipientData` can carry `Identity`, `AuditInfo`, `TokenMetadata`, and `TokenMetadataAuditInfo`.

Wire messages use JSON sessions (`token/services/utils/json/session`); the diagrams name the Go types being sent or received.

**Response paths.** In `RespondRequestRecipientIdentityView`, after the wallet lookup:

- If `recipientRequest.RecipientData != nil`, the responder checks `OwnerWallet.Contains` for `RecipientData.Identity`, then sends a **slim acknowledgement** (`RecipientResponse` with no `RecipientData`, only a `Signature`) back on the session (echo path). The initiator already holds the full `RecipientData` and uses its own copy.
- If `recipientRequest.RecipientData == nil`, the responder calls `OwnerWallet.GetRecipientData` and sends a full `RecipientResponse` carrying the wallet-produced `RecipientData` plus a `Signature` (fresh path).

**Nonce / Signature Binding.** Every `RecipientRequest` (and `ExchangeRecipientRequest`) carries a cryptographic nonce (`NonceSize` bytes) generated by the initiator. The responder signs an *attestation message* — a DER-encoded (`encoding/asn1`) structure that captures every field of the received request (TMSID, wallet id, identity, multisig flag, policy, nonce) together with the session id and the context id — using the private key corresponding to the returned identity (obtained via `tms.SigService().GetSigner`). The initiator rebuilds the same structure and verifies the signature with `tms.SigService().OwnerVerifier` **before** registering the identity. The exchange flow is mutual: `ExchangeRecipientRequest.Signature` proves that the initiator owns the recipient identity it asks the responder to register and bind. The session id and context id are propagated in the message header, so both parties reconstruct identical bytes. ASN.1's tag-length-value framing keeps field boundaries explicit, removing the concatenation ambiguity a flat nonce/identity message would allow. This binds the attestation to one specific request, session, and context, preventing identity-spoofing and replay where a compromised session substitutes a different party's identity bytes.

**Node and Direction Binding.** The attestation also carries a protocol/direction tag, the signer node and the verifier node. Each side builds both nodes from its own view of the session, never from message fields: the responder's signer is `context.Me()` and its verifier is `session.Info().Caller`; the initiator resolves the peer node from the session's `RemotePKID`, or from the endpoint resolver of the party it dialed. The tags are `panurus/ttx/recipient/v1/request-reply`, `.../exchange-request`, `.../exchange-reply`, `.../composite-local`, `panurus/ttx/withdrawal/v1/request` and `panurus/ttx/upgrade/v1/request`. A reply signed for one verifier, direction or protocol therefore fails verification elsewhere, so a relay node cannot forward it to a requester that did not ask for it, and a withdrawal or upgrade attestation cannot stand in for a recipient reply. After a successful signature verification the identity is bound with `BindProven` to the peer node, which replaces a row planted earlier; on the unsigned echo path (remote wallet on the responder), `Bind` is used instead so an unverified reply cannot overwrite an existing binding. The exchange initiator also rejects a reply that echoes its own identity. The attestation format changed: nodes running an older version cannot verify the new attestations.

**Multisig and policy follow-ups.** When a composite identity was requested, the initiator sends `MultisigRecipientData` or `PolicyRecipientData` after the first exchange. Before changing local state, the responder checks that component identities, audit information, nodes, and recipients have equal cardinality; that ordered recipients match the composite components; that the responder's attested identity is included; and that a policy identity matches the policy requested in phase one.

**Composite slot proofs.** The follow-up also carries `Proofs`, one `SlotProof` per slot, and `Nodes[i]` is the node that proved `Recipients[i]` to the initiator, not the party identity the initiator dialed. A co-owner binds `Recipients[i]` to `Nodes[i]` only if `Proofs[i]` proves it, so an initiator cannot bind another party's identity to a node of its choice (#2646):

- *Remote slot.* `Proofs[i]` carries the request-reply attestation that slot's key signed for the initiator: its wallet id, nonce, session id and signature. The co-owner rebuilds the message with `Nodes[i]` as the signer node, its caller as the verifier node, its own `context.ID()` (binding the proof to this view's context id), and the TMS ID, multisig flag and policy of its own request, then verifies it with `OwnerVerifier(Recipients[i])`. The signer node is the slot's own `context.Me()`, so the signature is the key's statement of its node.
- *Local slot* (`Local`). For a slot it holds itself, the initiator signs the same message with a fresh nonce, the fixed session id `composite-local`, its `context.ID()`, the tag `panurus/ttx/recipient/v1/composite-local`, and itself as both signer and verifier node. It verifies only if `Nodes[i]` is the caller.

The co-owner checks every proof before it changes any local state. A signature that does not verify, or a `Proofs` list whose length differs from `Recipients`, rejects the follow-up, so an initiator that sends no proofs (an older release) is rejected: upgrade the co-owners together. A slot with no signature is not bound but not rejected either: its key is in a remote wallet, which cannot sign (the echo path), or in recipient data the initiator holds but cannot sign for. Such a slot is routed only by what the co-owner already knows. A verified slot's node must resolve in the co-owner's endpoint service; if it resolves to the co-owner itself, it is skipped when `SigService().IsMe` confirms another local wallet on this node holds that slot (already bound in phase one), and rejected otherwise. Any other proven slot is bound with `BindProven` to the resolved node, so it replaces a row planted earlier. Every node must be non-empty. The co-owner's own slot is not bound again: it bound that identity to itself when it answered, and the co-owner only checks that `Nodes[i]` for that slot is, or resolves to, its own node (`resolveCompositeNodes`). Note the trust boundary of the two-phase protocol: a `SlotProof` is signed by `Recipients[i]`'s token key rather than `Nodes[i]`'s node key, so while an initiator cannot hijack another party's identity, a party that controls a token key can still name another known node as `Nodes[i]`.

#### `RequestRecipientIdentityView` / `RespondRequestRecipientIdentityView`

```mermaid
sequenceDiagram
    autonumber
    participant I as Initiator
    participant R as Responder

    rect rgba(230, 230, 250, 0.35)
        Note over I,R: Phase 1 - Identity request (with nonce)
        I->>I: nonce = GetRandomNonce()
        I->>R: RecipientRequest{TMSID, WalletID, RecipientData?, MultiSig, Policy, Nonce}
    end

    rect rgba(255, 245, 238, 0.5)
        Note over R: Phase 2 - Responder decision, attestation, and reply
        R->>R: Reject if Nonce is empty
        R->>R: msg = asn1(request fields + session id + context id + identity)
        alt RecipientRequest.RecipientData != nil (echo path)
            R->>R: Verify wallet contains RecipientData.Identity
            R->>R: sig = Sign(msg)
            R->>R: endpoint.Bind(context.Me, identity)
            R-->>I: RecipientResponse{Signature: sig} (slim ack, no RecipientData)
        else RecipientRequest.RecipientData == nil (fresh path)
            R->>R: recipientData = wallet.GetRecipientData()
            R->>R: sig = Sign(msg with recipientData.Identity)
            R->>R: endpoint.Bind(context.Me, recipientData.Identity)
            R-->>I: RecipientResponse{RecipientData, Signature: sig}
        end
    end

    rect rgba(240, 255, 240, 0.45)
        Note over I,R: Phase 3 - Initiator verification, registration, bindings
        I->>I: Determine recipientData (own copy on echo, response on fresh)
        I->>I: msg = asn1(request fields + session id + context id + recipientData.Identity)
        I->>I: verifier = OwnerVerifier(recipientData.Identity)
        I->>I: verifier.Verify(msg, resp.Signature)
        I->>I: RegisterRecipientIdentity(recipientData)
        I->>I: endpoint.Bind(requested FSC identity, recipientData.Identity)
    end

    rect rgba(245, 245, 245, 0.55)
        Note over I,R: Optional multisig extension
        opt MultiSig == true
            I-->>R: MultisigRecipientData{RecipientData, Nodes, Recipients, Proofs}
            R->>R: Verify Proofs[i] for every other slot
            R->>R: RegisterRecipientIdentity(multisig data)
            R->>R: endpoint.BindProven(Node -> Recipient, each proven slot)
        end
    end
```

#### `ExchangeRecipientIdentitiesView` / `RespondExchangeRecipientIdentitiesView`

```mermaid
sequenceDiagram
    autonumber
    participant I as Initiator
    participant R as Responder

    rect rgba(230, 230, 250, 0.35)
        Note over I,R: Phase 1 - Exchange request (with nonce)
        I->>I: nonce = GetRandomNonce()
        I->>I: initiatorSig = Sign(attestation for RecipientData(local))
        I->>R: ExchangeRecipientRequest{TMSID, WalletID, RecipientData(local), Nonce, Signature: initiatorSig}
    end

    rect rgba(255, 245, 238, 0.5)
        Note over R: Phase 2 - Responder processing with attestation
        R->>R: Reject if Nonce, RecipientData, or initiator Signature is empty
        R->>R: Verify initiator attestation before state mutation or disclosure
        R->>R: RegisterRecipientIdentity(request.RecipientData)
        R->>R: recipientData = wallet.GetRecipientData()
        R->>R: msg = asn1(request fields + session id + context id + recipientData.Identity)
        R->>R: sig = Sign(msg)
        R->>R: endpoint.Bind(context.Me, recipientData.Identity)
        R->>R: endpoint.Bind(session caller, request.RecipientData.Identity)
        R-->>I: ExchangeRecipientResponse{RecipientData, Signature: sig}
    end

    rect rgba(240, 255, 240, 0.45)
        Note over I,R: Phase 3 - Initiator verification, registration, bindings
        I->>I: msg = asn1(request fields + session id + context id + resp.RecipientData.Identity)
        I->>I: verifier = OwnerVerifier(resp.RecipientData.Identity)
        I->>I: verifier.Verify(msg, resp.Signature)
        I->>I: RegisterRecipientIdentity(resp.RecipientData)
        I->>I: endpoint.Bind(other FSC identity, resp.RecipientData.Identity)
    end
```

### PolicyIdentity — Boolean-Expression-Governed Ownership

The TTX service supports **PolicyIdentity** owners: tokens whose spending requires satisfying a boolean expression over a set of component identities.  This enables richer access-control than simple multisig (M-of-N) — for example, an OR clause where any single co-owner may spend unilaterally, or complex nested expressions.

#### Creating a PolicyIdentity

Call `RequestPolicyIdentity` (in `token/services/ttx/recipients.go`) to negotiate a composite identity from all co-owners before building the transfer:

```go
recipient, err := bptx.RequestRecipientIdentity(ctx, "$0 OR $1",
    []view.Identity{bobFSCIdentity, charlieFSCIdentity},
    token.WithTMSIDPointer(tmsID),
)
```

Each co-owner's node responds with its component identity; Panurus assembles the `PolicyIdentity` envelope automatically.

#### Policy Expression Syntax

| Expression | Meaning |
|:-----------|:--------|
| `$0 OR $1` | Either component 0 **or** component 1 can spend alone. |
| `$0 AND $1` | Both component 0 **and** component 1 must sign. |
| `($0 OR $1) AND $2` | One of the first two parties plus party 2 must sign. |

`$N` is a zero-based index into the ordered component identity list supplied when creating the token.

#### Spending — OR Policy

For an OR policy the initiator alone can satisfy the policy.  Pass `WithPolicySigners` to restrict signature collection to only the signing party's slot; the remaining slots are left nil (which is valid for OR branches):

```go
_, err = context.RunView(ttx.NewCollectEndorsementsView(tx,
    ttx.WithPolicySigners(myComponentIdentity),
))
```

#### Spending — AND Policy

For an AND policy all co-owners must endorse.  Use `RequestSpendView` (in `token/services/ttx/boolpolicy/spend.go`) to notify co-owners before assembling the transaction, then collect endorsements from all components without restriction:

```go
_, err = context.RunView(bptx.NewRequestSpendView(unspentToken, serviceOpts...))
// ... build tx ...
_, err = context.RunView(ttx.NewCollectEndorsementsView(tx))
```

Co-owners run `ReceiveSpendTxView` (via `ReceiveSpendTx`) on their side, which ACKs the spend request and returns the assembled transaction *without* endorsing it. The application then inspects the transaction (e.g. confirming it consumes the expected token and does not include other tokens owned by this node) and explicitly calls `ttx.NewEndorseView(tx)` to sign once those checks pass.

#### Spend Coordination Wire Flow

The same coordination protocol is implemented in `token/services/ttx/multisig/spend.go` (for AND multisig) and in `token/services/ttx/boolpolicy/spend.go` (for AND policies). Both follow the shape below; the responder must verify that the assembled transaction actually consumes the token referenced by the `SpendRequest` it approved.

```mermaid
sequenceDiagram
    autonumber
    participant I as Initiator (RequestSpendView)
    participant R as Co-owner (ReceiveSpendTxView)
    participant App as Co-owner application code

    rect rgba(230, 230, 250, 0.35)
        Note over I,R: Phase 1 - Spend approval request
        I->>R: SpendRequest{Token: UnspentToken to spend}
        R->>R: ReceiveSpendRequest, decide to approve
        R-->>I: SpendResponse{}
    end

    rect rgba(255, 245, 238, 0.5)
        Note over I,R: Phase 2 - Transaction assembly and delivery
        I->>I: Assemble transaction consuming SpendRequest.Token
        I->>R: Transaction (via ttx.ReceiveTransaction)
        R-->>App: tx (returned by ReceiveSpendTxView)
    end

    rect rgba(240, 255, 240, 0.45)
        Note over App: Phase 3 - Business-logic checks (application owns these)
        App->>App: Inspect tx.Request().Inputs(ctx) etc.
        alt checks pass
            App->>R: context.RunView(ttx.NewEndorseView(tx))
            R-->>I: Signed transaction
        else checks fail
            App-->>I: Abort (no signature produced)
        end
    end
```

The split between Phase 2 (library receives the tx) and Phase 3 (application inspects + endorses) is deliberate: the library does not assume a single check policy. Two checks worth running in most deployments — and easy to express with `tx.Request().Inputs(ctx)` — are (a) the tx consumes the token named in the `SpendRequest`, and (b) the tx does not consume any other token owned by this node (see `extractRequiredSigners` in `endorse.go` for the ownership-check pattern). Without these, a co-owner who reviews and approves a spend for token `T_a` could be made to sign a transaction consuming a different token `T_b` co-owned by the same group.

The token IDs and senders that `Request.Inputs()` reports come from the request metadata, which the signatures do not cover. The library therefore enforces the following invariants:

- `TransferMetadata.Match` and `IssueMetadata.Match` reject a metadata token ID that differs from the action input at the same position, reject partial omission of input token IDs or input senders within an action, enforce exact `ExtraSigners` matching, and bind present transfer input senders to the signed action's input owners (via `TransferInputOwnersProvider`, implemented by `fabtoken` and `zkatdlog`, requiring a single non-nil sender matching the input token's owner).
- `IsValid`, `Request.Inputs()`, `Request.Outputs()`, and `InputsAndOutputs()` enforce that action metadata counts and per-index action kinds match the request's actions (preventing phantom or swapped metadata entries) and bind any listed `TransferMetadata.OwnerSigners` to `sameowner.OwnerSignersResolver.OwnerSigners`. `Deserializer.MatchIdentity` verifies present input sender audit info in `IsValid`, `Request.Inputs()`, and `InputsAndOutputs()`, and verifies present output recipient audit info in `IsValid`, `Request.Outputs()`, and `InputsAndOutputs()`.
- All-nil input metadata remains valid in `Match` for filtered copies (`IsValid`, `InputsAndOutputs`), while `Request.Inputs()` fails if any transfer action omits input sender metadata or omits input token ID metadata on a non-graph-hiding action, so a peer cannot hide an extra action behind a filtered-looking entry. Actions that do not expose input IDs or owners (graph hiding) leave driver-specific validation to the driver. Note that `Request.Inputs()` only deserializes and matches transfer actions; callers must still validate the request with `IsValid` (performed by default by `ReceiveTransaction`) so issue actions are matched as well.

Because `IsValid` and `InputsAndOutputs` silently skip filtered/empty actions, applications must:

- Use `Request.Inputs()` (or `AuditRecord`) — never `InputsAndOutputs()` — for pre-endorsement authorization checks.
- Match both `in.Id.Equal(request.Token.Id)` **and** `in.Owner.Equal(request.Token.Owner)` when identifying the approved input (never `in.Id` alone): `ReceiveSpendRequestView` validates that `request.Token.Owner` unwraps as a valid multisig or policy composite identity, so binding `in.Owner` to `request.Token.Owner` prevents a malicious initiator from spoofing `SpendRequest{Token: {Id: TB, Owner: <valid composite>}}` to trick a responder into signing a spend of its own single-owner token `TB`.
- Inspect `IssueSigners()` and `Transfers()` (`Issuer`, `ExtraSigners`, and `OwnerSigners`) in addition to `Request.Inputs()`, since `Request.Inputs()` covers transfer inputs only. For `OwnerSigners`, also check `OwnerSignerAuditInfo` + `sigService.DeriveSigner`, because `EndorseView` derives signers on the fly for `sameowner` combined identities that are not registered in `sigService.IsMe`.
- Recursively unwrap composite identities (`multisig` and `boolpolicy`) when checking ownership with `sigService.IsMe` (as demonstrated by `assertCoOwnerSpendAllowed` / `isMeOrComponent` in `MultiSigAcceptSpendView` and `PolicyAcceptSpendView`): bare `sigService.IsMe(ctx, id)` returns `false` for an unregistered composite wrapping one of this node's keys, whereas `EndorseView`'s `extractRequiredSigners` unwraps composites and signs with matching leaf keys.

#### Wallet and Authorization

The `boolpolicy.OwnerWallet` (in `token/services/ttx/boolpolicy/wallet.go`) wraps a standard owner wallet and filters the token list to policy-type tokens.  `VerifyApprover` can be used to assert that a given identity is one of the named component identities before allowing a spend.

The `EscrowAuth` struct (in `token/services/ttx/boolpolicy/auth.go`) implements the `Authorization` interface: `IsMine` returns true if any component identity of the policy token belongs to one of the node's owner wallets.

## Interactive Protocol Versioning

Every interactive protocol message in `ttx` is wrapped in a versioned envelope defined in `token/services/utils/json/session/envelope.go`. The envelope is what each initiator/responder pair actually exchanges; the per-flow payload structs ride inside the `Body` field.

```go
type Envelope struct {
    Version uint32          `json:"v"`   // monotonic protocol version (mandatory)
    Type    string          `json:"t"`   // message-type discriminator (mandatory)
    Body    json.RawMessage `json:"b"`   // the actual payload
}
```

Views send with `SendTyped(s, ctx, payload, TypeXxx)` / `SendEnvelopeOnSession(...)` and receive with `ReceiveTyped(s, TypeXxx, &dst)` (and the `WithTimeout` variants). These helpers handle envelope wrapping, version/type validation, and metrics in one call so view code stays focused on the payload.

### Message Types

The message-type discriminators live with the service that uses them — the ttx constants in `token/services/ttx/protocol_messages.go`, and the HTLC interop one in `token/services/interop/htlc/distribute.go` — not in the generic `session` package.

| Constant | Value | Used by |
|----------|-------|---------|
| `TypeRecipientRequest` / `TypeRecipientResponse` | `recipient_req` / `recipient_resp` | `recipients.go` request flow |
| `TypeExchangeRecipientRequest` / `TypeExchangeRecipientResp` | `exchange_req` / `exchange_resp` | `recipients.go` exchange flow |
| `TypeMultisigRecipientData` / `TypePolicyRecipientData` | `multisig_data` / `policy_data` | recipient follow-ups for multisig / policy identities |
| `TypeWithdrawalRequest` / `TypeWithdrawalChallenge` / `TypeWithdrawalResponse` | `withdrawal_req` / `withdrawal_challenge` / `withdrawal_resp` | `withdrawal.go` |
| `TypeUpgradeAgreement` / `TypeUpgradeRequest` | `upgrade_agree` / `upgrade_req` | `upgrade.go` |
| `TypeSpendRequest` / `TypeSpendResponse` | `spend_req` / `spend_resp` | `multisig/spend.go`, `boolpolicy/spend.go` |
| `TypeSignatureRequest` / `TypeSignature` | `sig_req` / `signature` | `collectendorsements.go`, `endorse.go`, `accept.go`, `auditor.go` |
| `TypeTransaction` / `TypeTransactionResponse` | `transaction` / `tx_resp` | tx distribution in `collectendorsements.go`, `auditor.go`, `collectactions.go`, `receivetx.go` |
| `TypeActions` / `TypeActionTransfer` | `actions` / `action_transfer` | `collectactions.go` |
| `TypeHTLCTerms` (htlc pkg) | `htlc_terms` | `interop/htlc/distribute.go` |

Two reusable payload structs back the byte-oriented flows: `TransactionPayload{Raw []byte}` carries a serialized transaction, and `SignaturePayload{Signature []byte}` carries a signature.

### Strict Mode and Errors

Receivers reject any envelope whose `Version` differs from `CurrentVersion`, or whose `Type` is missing or does not match the expected type — there is no silent fallback to a legacy shape. Failures surface as the sentinel errors in `envelope.go`:

- `ErrMissingVersion` — `Version` is zero / absent
- `ErrVersionMismatch` (also returned as `*VersionError` with `Expected`/`Received`) — version differs from `CurrentVersion`
- `ErrTypeMismatch` — received `Type` ≠ expected
- `ErrInvalidEnvelope` — payload did not parse as an envelope

All satisfy `errors.Is`. `VersionCompatibility` / `IsCompatible(local, remote)` declare which versions interoperate (v1 ↔ v1 only).

### Metrics

`EnvelopeMetrics` (in `metrics.go`) records per-type sent/received counters, an error counter, and a body-size histogram. It is registered once per process from the metrics provider obtained via FSC `platform/view/services/metrics#GetProvider`, resolved lazily by the session constructors (`JSON`, `NewFromSession`, …) and read by the typed send/receive helpers. A node with no metrics provider simply runs with metrics disabled.

## Withdrawal Flow

The withdrawal protocol (`withdrawal.go`) lets a wallet ask an issuer to mint tokens to a freshly generated recipient identity. It uses a **three-message challenge-response** so that freshness is controlled by the issuer — the issuer samples the nonce, which prevents an attacker from pre-computing a valid `(nonce, signature)` pair and replaying it across sessions.

```mermaid
sequenceDiagram
    autonumber
    participant I as Initiator (RequestWithdrawalView)
    participant Iss as Issuer (ReceiveWithdrawalRequestView)

    rect rgba(230, 230, 250, 0.35)
        Note over I,Iss: Phase 1 - Request
        I->>I: Resolve local wallet (r.Wallet)
        I->>I: If caller-supplied RecipientData: w.RegisterRecipient(RecipientData) else w.GetRecipientData()
        I->>Iss: Envelope{t:"withdrawal_req", b:WithdrawalRequest{TMSID, RecipientData, TokenType, Amount, NotAnonymous}}
    end

    rect rgba(255, 245, 238, 0.5)
        Note over Iss: Phase 2 - Challenge
        Iss->>Iss: nonce = GetRandomNonce()
        Iss-->>I: Envelope{t:"withdrawal_challenge", b:WithdrawalChallenge{Nonce}}
    end

    rect rgba(240, 255, 240, 0.45)
        Note over I: Phase 3 - Response
        I->>I: msg = asn1(TMSID + nil walletID + RecipientData.Identity + nonce + session id + context id)
        I->>I: sig = Sign(msg)
        I->>Iss: Envelope{t:"withdrawal_resp", b:WithdrawalResponse{Signature: sig}}
    end

    rect rgba(245, 245, 245, 0.55)
        Note over Iss: Phase 4 - Verification and registration
        Iss->>Iss: msg = asn1(same fields, using issuer-held nonce)
        Iss->>Iss: verifier.Verify(msg, resp.Signature)
        Iss->>Iss: RegisterRecipientIdentity(request.RecipientData)
        Iss->>Iss: endpoint.Bind(caller -> RecipientData.Identity)
        Note over I,Iss: Session returned to caller for the issuance/endorsement flow
    end
```

The attestation message is the same DER-encoded (`encoding/asn1`) structure used by the recipient-identity protocols, with `walletID` fixed to `nil` — the issuer does not need to know the requester's wallet identifier.

### Caller-supplied recipient data (external wallet)

A caller can drive the withdrawal for a recipient identity it generated outside the local
wallet (an "external wallet") by passing `RecipientData` directly to
`RequestWithdrawalForRecipient`. Before this data is sent to the issuer,
`RequestWithdrawalView.getRecipientIdentity` resolves the caller's local `r.Wallet` and calls
`OwnerWallet.RegisterRecipient(ctx, RecipientData)` on it. For an `AnonymousOwnerWallet` this
runs `Deserializer.MatchIdentity(Identity, AuditInfo)` before registering and binding the
identity, so a caller-supplied `Identity`/`AuditInfo` pair that doesn't match is rejected with
an error and the withdrawal request is never sent. For a `LongTermOwnerWallet`,
`RegisterRecipient` accepts exactly two shapes: the wallet's own long-term identity with its
exact audit info, or a well-formed boolpolicy composite identity that lists the wallet's
identity among its components (the rest recipient of a transfer spending policy-owned inputs).
Anything else is rejected with an error.

## Token Upgrade Flow

The upgrade protocol (`upgrade.go`) exchanges old-format tokens for new-format ones over two round-trips: an agreement that establishes a fresh challenge, then a request carrying the proof.

```mermaid
sequenceDiagram
    autonumber
    participant I as Initiator (UpgradeTokensInitiatorView)
    participant Iss as Issuer (UpgradeTokensResponderView)

    I->>Iss: Envelope{t:"upgrade_agree", b:UpgradeTokensAgreement{}}
    Iss->>Iss: NewUpgradeChallenge, set TMSID
    Iss-->>I: Envelope{t:"upgrade_agree", b:UpgradeTokensAgreement{Challenge, TMSID}}
    I->>I: GenUpgradeProof(challenge, tokens), resolve recipient identity, sign attestation
    I->>Iss: Envelope{t:"upgrade_req", b:UpgradeTokensRequest{ID, TMSID, RecipientData, Tokens, Proof, Signature}}
    Iss->>Iss: Verify request.ID == challenge, verify TMS matches
    Iss->>Iss: Verify attestation, register recipient, bind it to the caller
    Note over I,Iss: Responder continues with issuance, session returned to caller
```

The responder checks `request.ID` byte-for-byte against the challenge it issued, so a stale or substituted request is rejected before any proof verification.

`Signature` is the key-ownership attestation of the recipient identity, the same `buildAttestationMessage` the withdrawal flow uses. It covers the protocol tag (`panurus/ttx/upgrade/v1/request`), the signer and verifier nodes, the TMS ID, the identity, the issuer's challenge, the session ID and the context ID. The responder verifies it before it registers the recipient and binds the identity to the caller with `BindProven`, so a caller cannot bind another party's identity to itself. A request without a valid signature is rejected. An initiator that does not sign (a release before this change) is rejected too: upgrade both sides together. When the initiator passes `RecipientData` it does not hold, it must pass an external wallet signer (`WithExternalWalletSigner`), as for withdrawal. A remote wallet cannot sign a fresh attestation locally, so it must use the same option.

## Endorsement and Signature Collection

`CollectEndorsementsView` (`collectendorsements.go`) gathers the signatures that make a transaction valid, then distributes the assembled transaction. Two message exchanges are involved, both enveloped:

```mermaid
sequenceDiagram
    autonumber
    participant I as Initiator (CollectEndorsementsView)
    participant P as Party (EndorseView)

    rect rgba(230, 230, 250, 0.35)
        Note over I,P: Signature collection (per required signer)
        I->>P: Envelope{t:"sig_req", b:SignatureRequest{TX, Signer}}
        P->>P: Verify expected identity, sign
        P-->>I: Envelope{t:"signature", b:SignaturePayload{Signature}}
    end

    rect rgba(240, 255, 240, 0.45)
        Note over I,P: Transaction distribution (per recipient)
        I->>P: Envelope{t:"transaction", b:TransactionPayload{Raw}}
        P->>P: ReceiveTransaction, AcceptView checks + signs ack
        P-->>I: Envelope{t:"signature", b:SignaturePayload{Signature}}
    end
```

The initiator sends one signature request per distinct signer per group — the issue actions, the transfer actions, and the components of each composite (multisig or policy) identity are separate groups. So an identity signing two transfers is asked once, while one signing an issue and a transfer is asked twice.

The responder derives the same list but treats it as an **upper bound**: the initiator may send fewer, since `WithPolicySigners` can narrow a policy identity to one OR branch. Collection therefore ends when the initiator starts distributing the transaction, and each request is matched against the outstanding signers so an unexpected identity gets no signature.

`EndorseView` (`endorse.go`) is the responder for the signature-request leg; before acknowledging the final distribution it requires the token actions, TMS identity, network transaction creator/nonce, signer, transient data, and application metadata to match the transaction it reviewed. `AcceptView` (`accept.go`) responds to the transaction-distribution leg with a signed acknowledgement. The acknowledgement is a signature by the node's default identity over `ackMessage(tmsID, txID, raw)` (`ack.go`): the SHA-256 digest of the label `panurus/ttx/ack/v1`, the TMS ID, the transaction ID and the SHA-256 of the received bytes. `CollectEndorsementsView` verifies the same digest. A node that signs the peer's bytes directly would give the peer a signature that the FSC remote view API accepts as a command; see [TTX Responder Threat Model](ttx/ttx_responder_security.md#acknowledgement-signature). `ReceiveTransactionView` (`receivetx.go`) unwraps the envelope and accepts `TypeTransaction`, `TypeTransactionResponse`, or `TypeSignatureRequest`. Transaction and transient ASN.1 decoders reject trailing data, duplicate transient keys, and key/value cardinality mismatches.

## Auditor Approval Flow

`AuditingViewInitiator` (`auditor.go`) sends the assembled transaction to the auditor and waits for the auditor's signature; `AuditApproveView` audits, signs, and returns it.

```mermaid
sequenceDiagram
    autonumber
    participant I as Initiator (AuditingViewInitiator)
    participant A as Auditor (AuditApproveView)

    I->>A: Envelope{t:"transaction", b:TransactionPayload{Raw}}
    A->>A: ReceiveTransaction, Append audit records, sign
    A-->>I: Envelope{t:"signature", b:SignaturePayload{Signature}}
    I->>I: Verify auditor signature
```

### Local Sessions and Close Semantics

When the auditor is also the initiator of the transaction — an issuer that audits its own transactions, for example — FSC cannot open a communication session to the node itself. `startLocal` (`auditor.go`) therefore wires the initiator and its registered responder together with `NewLocalBidirectionalChannel` (`session.go`), which hands out two `view.Session` ends — `LeftSession` for the initiator, `RightSession` for the responder — backed by one buffered channel per direction (capacity `messageBufferSize`, 10 messages).

The two ends share their closed state, so **`Close()` on either end terminates the conversation in both directions**; both message channels are closed. Concretely:

- A peer parked on `Receive()` is released and observes a `nil` message instead of blocking until its context expires. `Receive()` always returns a usable channel — it never returns `nil`.
- Messages already buffered when the close happens stay readable: closing does not discard what was sent before it.
- Any later `Send`/`SendError` on **either** end fails with `session is closed` instead of silently succeeding into a buffer nobody drains. A send already parked on a full buffer is released with that same error.
- `Info().Closed` reports `true` on both ends once either one has been closed.

`Close()` is idempotent and safe to call concurrently from both ends; it returns only once the message channels really are closed. A `Send` honours its context only under backpressure: a send that fits in the buffer returns `nil` regardless of the context, even one already cancelled, while a send parked on a full buffer returns the wrapped `ctx.Err()` if the context is cancelled before the buffer drains or the session is closed.

This is a behaviour change for callers written against the previous implementation, where `Close()` marked only the closing end and a `Send` after the peer had closed reported success. Closing one end and continuing to use the other, or treating a post-close `Send` as delivered, is now an error.

## Collect Actions Flow

`collectActionsView` (`collectactions.go`) drives a transfer where the action originates with a remote party: it ships the transaction and the requested actions, and receives the assembled transaction back.

```mermaid
sequenceDiagram
    autonumber
    participant I as Initiator (collectActionsView)
    participant R as Responder (receiveActionsView / collectActionsResponderView)

    I->>R: Envelope{t:"transaction", b:TransactionPayload{Raw}}
    I->>R: Envelope{t:"actions", b:Actions}
    I->>R: Envelope{t:"action_transfer", b:ActionTransfer}
    R->>R: Receive transaction, actions, action, then assemble
    R-->>I: Envelope{t:"tx_resp", b:TransactionPayload{Raw}}
```

On each response, the initiator merges the returned payload into its transaction. The
returned token request must be a superset-extension of the current one (its actions must
start with exactly the actions already present, in the same order, which is what this
round-trip protocol produces). The metadata of those actions, and any application
metadata already set, must be unchanged; the response may only add new entries.
A violation is treated as an error rather than silently accepted.
Transient entries from the response are merged in; if a key is already set
locally with a different value, the merge fails rather than silently picking one side.

**What the initiator signs.** `CollectEndorsementsView` signs for every signer of the request that this node controls. Before it merges a response, `collectRemote` therefore refuses a response whose new actions would make the node sign for something it did not author:

- Any new non-transfer action (such as an issue action, by its type or by its metadata) is refused. `ActionTransfer` requests a transfer only.
- A new transfer is refused if any of its signers is controlled by this node: the owner signers (or the input senders), the issuer, and the extra signers. A multisig or policy identity is expanded first, within the node's identity nesting limits, so a local key in a component is found.
- Control is `SignatureService.IsMe`, a resolvable local signer, a local owner wallet, or a locally derivable owner signer (`deriveOwnerSigner` / `SignatureService.DeriveSigner`), matching all local signing paths in `CollectEndorsementsView`. If this cannot be determined, the response is refused.

The check reads the request metadata, which is what signing reads too. It runs after `Request.IsValid`, which already matches the metadata against the actions.

Separately, `collectRemote` verifies via `verifyCollectedActionTransfer` that the response appends exactly one transfer action and increases outputs to `ActionTransfer.Recipient` of `ActionTransfer.Type` by at least `ActionTransfer.Amount`. Callers should still verify any higher-level application invariants (such as exact swap terms, as `SwapInitiatorView` does) before `CollectEndorsementsView`. A caller that also redeems tokens of an issuer it controls must not collect those actions with `CollectActionsView`.

**Identity binding.** After each remote collection, `appendResponse` records the external identities (senders, extra signers, receivers not in a local wallet) of the actions that collection added as *routing hints* for that party's node (`Request.BindActionsFrom`). A hint is not proof that the party owns the identity, so it is not written to the endpoint store. It lives in memory, for this transaction only, and an identity claimed by two different nodes loses its hint, so it is unroutable and the transaction fails closed. Actions already in the request keep their hints. The initiator's own recipients are bound by the recipient exchange flow, not here.

`CollectEndorsementsView` uses a hint only when the endpoint store cannot resolve the identity: the store always wins. `route` returns the hinted node, and that node is the session target and the grouping key for signature requests and for distribution. The auditor never uses a hint. Once a hinted signer's signature verifies, the signer is bound to its node in the endpoint store (`Bind`, which keeps an existing owner). A receiver never signs, so its hint is never persisted.

A valid signature proves the key signed this request. It does not prove that the node that answered holds the key: a node that relays a signature the owner gave on the same request can still plant a row. That gap belongs to the attestation issue #2645. The multisig and policy follow-ups bind `Nodes[i]` to `Recipients[i]` only after the slot's proof verifies (see *Composite slot proofs* under [Recipient Protocol Flows](#recipient-protocol-flows-recipientsgo)).

## Token Operations

The TTX service supports three primary operations through the `TokenRequest` API:

### Issue
Allows authorized issuers to create new tokens. The service:
1.  Retrieves the issuer's identity from the internal **Identity Service**.
2.  Generates an "Issue Action" using the driver-specific logic.
3.  Adds the action and its metadata to the transaction request.

### Transfer
Enables the transfer of token ownership. The service:
1.  Uses the **Selector Service** to pick spendable tokens (UTXOs) that cover the requested amount.
2.  Locks the selected tokens in the local `TokenLocks` table to prevent double-spending.
3.  Generates a "Transfer Action" that consumes the selected tokens and creates new ones for the recipients.

### Redeem
A specialized transfer where the recipient is "hidden" or "empty," effectively removing the tokens from circulation on the ledger.

Redeem supports an enhanced flow where an issuer signature is required as part of transfer validation:
1. Add the redeem action with `tx.Redeem(...)`.
2. If the issuer endpoint cannot be resolved automatically, pass `ttx.WithFSCIssuerIdentity(...)` so the initiator can contact the issuer for endorsement.
3. Optionally pass `ttx.WithIssuerPublicParamsPublicKey(...)` to pin which issuer public-parameters signing key must authorize the redeem.
4. Run `CollectEndorsementsView` to collect owner, auditor (if configured), and issuer signatures.

When the public parameters list authorized issuers (`PP.IssuerIDs` is populated), the validator requires the redeem-approving issuer to be a member of that list, not merely to be *some* identity with a valid signature: a redeem signed by an issuer outside `PP.IssuerIDs` is rejected. When `PP.IssuerIDs` is empty, no issuer signature is required at all (open policy).

On commit, a redeem output (empty owner) is attributed to the issuer that signed the transfer action. The issuer node stores the redeem as its own record (flagged `Redeemed`) so it counts toward that issuer wallet's `RedeemedBalance` and net `Balance`; redeems that cannot be attributed to a locally-known issuer are discarded rather than stored. See [Issuer Balance](../token_sdk_usage.md#issuer-balance-historygo).

## Collecting Endorsements

The `CollectEndorsementsView` is responsible for gathering all signatures required to make a transaction valid:
*   **Owner Signatures**: For every token spent, the service requests a signature from the node that owns the corresponding identity.
*   **Issuer Signatures**: For transactions involving token issuance and enhanced redeem flows that require issuer authorization.
*   **Auditor Signatures**: If the TMS is configured with an auditor, the transaction must be approved via the `AuditApproveView`.
*   **Network Endorsements**: The service delegates to the **Network Service** to obtain backend-specific endorsements (e.g., Fabric chaincode endorsements).

### Streaming signer for external wallets (`external.go`)

When the signing key for a wallet does not live on the node, `ttx.WithExternalWalletSigner(walletID, ews)`
registers an `ExternalWalletSigner` (`Sign(party, message)` plus `Done()`) that
`CollectEndorsementsView` calls instead of the local signature service. `external.go` provides an
implementation of that interface on top of an FSC stream, so the wallet holder can be the
application that invoked the view over `StreamCallView`:

*   `StreamExternalWalletSignerServer` sits on the view's end of the stream. It is constructed
    with the view's stream and passed to `WithExternalWalletSigner`; each `Sign` call sends a
    `SigRequest` message and blocks for the matching `SignResponse`, and `Done` sends a `Done`
    message once no further signatures are needed.
*   `StreamExternalWalletSignerClient` sits on the application's end. It is constructed with a
    `SignerProvider` over the local wallet, and its `Respond()` loop signs each incoming
    `SigRequest` and writes back a `SignResponse` until the `Done` message arrives.

All three message kinds travel inside a `StreamExternalWalletMsg` envelope (`Type` plus
JSON-encoded `Raw`).

`Respond()` returns `nil` once the peer signals `Done`. Otherwise it returns the failure that
terminated the exchange:

*   a signing failure (no signer for the party, or the signer itself failing) or a failure
    sending the response back;
*   a failure receiving or JSON-decoding a request. These are detected by the client's internal
    receive goroutine and handed to `Respond()` over a buffered error channel, so the caller
    gets the real transport or decoding error. The buffering matters: it lets that goroutine
    complete its send and exit rather than blocking forever on a channel nobody reads;
*   `Timeout waiting for stream input exceeded` if no message arrives within the configured
    timeout. `NewStreamExternalWalletSignerClient` defaults to one hour; use
    `NewStreamExternalWalletSignerClientWithTimeout` to choose another value. A timeout now means
    what it says — the stream went quiet — rather than masking a stream error.

However `Respond()` ends, it signals its receive goroutine to stop before returning, so a
request decoded after the caller has given up is dropped rather than left waiting for a
consumer that will never come. The client is therefore single-use: once `Respond()` has
returned, no further signatures are served on that stream.

## Distribution and Ordering

Once fully endorsed, the transaction metadata is distributed to all recipients so they can track and spend their new tokens. The initiator then uses the `OrderingView` to broadcast the transaction envelope to the network's ordering service.

Each remote node receives the metadata filtered by enrollment ID. Parties that resolve to the same long-term identity share one distribution entry. That entry collects the enrollment IDs of all those parties, so a node that hosts several recipients receives the metadata of all their outputs. Auditors receive the full metadata.

A party's enrollment ID comes from its local audit info. If there is none, for example for an owner paid by an action that a counterparty built, it comes from the audit info carried in the token request, but only if that audit info matches the party's identity. For x509 identities, this match checks only the enrollment ID against the certificate. A party without a usable enrollment ID is skipped if its node is already in the list. Otherwise the distribution fails.

## Finality and Discovery

The `FinalityView` allows applications to wait for a transaction to be committed to the ledger. Internally, Panurus's **Network Service** listens for ledger events. When a transaction reaches finality, the Network Service notifies Panurus, which then updates the local `Transactions DB` and `Tokens DB` to reflect the new state.

Waiting is push-first: each waiter registers a status listener on the local database (`TTXDB` or `AuditDB`), checks the status once to cover the registration race, and then blocks until a status event arrives. Status writes — including the confirmed commit path — push the event in-process. As a safety net for lost push events, a single fallback poller per database batch-fetches the statuses of all waited-on transactions (`GetStatuses`) and re-publishes terminal ones; it sweeps at the smallest polling interval among the active waiters (`WithPollingTimeout`, default 1s) and stops when no waiter remains. There is no per-transaction polling.

For the full picture — how the Network Service backends (Fabric, Chaguar) actually detect ledger finality, the decision logic that turns a validation code into a `TxStatus`, and exactly what changes in storage on each verdict — see [Token Transaction Finality](./finality.md).

### Transaction Recovery

Panurus includes an automatic recovery mechanism to handle pending transactions that may have lost their finality listeners due to node restarts, network interruptions, or other failures.
The recovery service is part of the **Storage Service** and is instantiated by the **Network Service** to recover transactions from either `TTXDB` (for regular transactions) or `AuditDB` (for auditor nodes).

For detailed information about the recovery mechanism, see:
- [Storage Service - Transaction Recovery](storage.md#transaction-recovery-service)
- [Configuration Guide - Recovery Parameters](../configuration.md), Section `Optional: token.tms.<name>.services.network.fabric.recovery`

### Interactive Protocol Timeout Budget

`ReceiveTransactionView` waits up to a fixed timeout for the full endorsement round-trip to
complete. That budget must exceed the sum of every wait it depends on, or the responder times
out on a transaction that was still legitimately in progress.

Signature collection runs `requestSignaturesOnIssues` and `requestSignaturesOnTransfers` as
serial phases, unconditionally, for any transaction carrying both. Each phase fans out
concurrently, one worker per node, so its cost is one phase bound rather than one per
identity — but the two phases are additive. A node's signers, grouped by the long-term
identity the endpoint service resolves, are asked in turn over one session. Distribution is
also per node, so the responder that answered the requests is the one that receives the
transaction. A signer whose node cannot be resolved, or resolves to an empty identity, is
asked on its own session. Sessions are opened before the fan-out; groups that the context
maps to the same session are merged, so no two workers read one session. These sessions are
not closed when collection fails: the context can return a session an earlier view opened,
such as the one `RequestRecipientIdentity` used, and its caller may still use it. The phase bound is `AnswerCollectionTimeout`, not the per-signer
`SigResponseTimeout`: the latter covers only the receive, while the session dial and
signature verification around it fall outside that window.

A node's requests run in turn, so one node must answer all its signers within one phase
bound. A node that hosts three signers and takes 45 s per signature exceeds the 2 min bound.
The bound does not grow with the group size, because that would break the invariant below.

**Invariant:** `responder receive > 2 x signature phase + audit + approval`

The responder reads signature requests under this same budget: that receive may be the one
that takes the distributed transaction, so it cannot carry a shorter deadline. The budget is
one deadline for the whole collection and the distributed transaction, not one per receive,
so N requests cannot extend the wait to N budgets. A timeout matches `ttx.ErrTimeout`. Only a
transaction envelope ends collection early; any other type fails with
`ErrHandlingSignatureRequests` before it is recorded in the envelope metrics, so a peer cannot
create metric series. A signature request after all derived signers have been answered, or a
request already received for a signer the node did not derive, fails with
`ErrSignerIdentityMismatch`.

| Leg | Constant | Value |
|---|---|---|
| Responder receive (the budget) | `ttx.DefaultReceiveTransactionTimeout` | 8 min |
| Signature phase (x2, serial) | `ttx.AnswerCollectionTimeout` | 2 min each |
| Auditor signature | `ttx.AuditTimeout` | 1 min |
| FSC-endorsement approval | `fsc.ApprovalTimeout` | 2 min |

The budget previously sat below the sum of the legs it must cover (2 + 2 + 1 + 2 = 7 min
minimum), so a transaction still legitimately in progress could time out. The budget is now
8 min, leaving 1 min of slack. See issue #1266. The unit test in
`receivetx_timeout_test.go` asserts the invariant directly so any future regression is
caught by CI rather than by hand.

The budget is intentionally a single named constant rather than an operator-configurable value:
exposing it independently invites recreating this same inversion. If the budget needs to be
tunable, it should be one endorsement budget per TMS with the individual waits derived from it.
