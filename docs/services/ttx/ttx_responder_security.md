# TTX Responder Threat Model

This document defines the responder-side threat model for the interactive protocols under `../../../token/services/ttx`. Every session envelope, transaction byte string, recipient structure, and spend request received from a remote initiator is hostile.

## Security Goals

A responder must:

- reject malformed input with an error rather than panic;
- release signatures or recipient data only after the protocol's authentication and consistency checks pass;
- avoid mutating identity, endpoint, wallet, or transaction state before validating the structures that authorize the mutation;
- bind acknowledgements to the transaction that the responder actually reviewed;
- reject ambiguous encodings rather than accepting multiple byte strings for the same logical message.

The application still decides whether a valid transaction satisfies its business rules. In particular, the multisig and policy spend flows deliberately return the assembled transaction so that application code can verify that it consumes the token named in the earlier `SpendRequest` before calling `EndorseView`.

## Trust Boundaries

| Boundary | Hostile input | Security-sensitive operation |
|----------|---------------|------------------------------|
| `ReceiveTransactionView` | Envelope body and ASN.1 transaction bytes | TMS lookup, request validation, persistence, later signatures |
| `EndorseView` | Signature request and final distributed transaction | Token-owner signature and node acknowledgement signature |
| Recipient responders | TMS ID, wallet ID, recipient data, nonce, composite follow-up | Recipient/audit-data release, signer registration, endpoint binding |
| Withdrawal and upgrade responders | Recipient data, key-ownership attestation, token/proof material | Recipient registration and endpoint binding, only after the attestation verifies |
| Multisig/policy spend responders | Serialized `SpendRequest` and assembled transaction | Application approval followed by token-owner endorsement |

## Acknowledgement signature

`AcceptView` and `EndorseView` acknowledge a distributed transaction with a signature by the node's default FSC identity. The FSC remote view API (`fsc.view.remote`) authenticates a command with a signature by the same identity, over the raw command bytes, with no domain separation. It also keeps unknown protobuf fields.

An acknowledgement over the peer's bytes would therefore be a cross-protocol signing oracle (GHSA-fp75-wf9h-gh57). A peer can build one byte string that is both a DER `TransactionSer` and a protobuf `Command` that names the victim node as creator. Only the transaction nonce, which the recipient does not check, carries the command. The recipient accepts the payment and signs the bytes. The peer submits the signature to the victim's view API and runs any registered view as the victim node.

The acknowledgement signs `ackMessage(tmsID, txID, raw) = SHA-256("panurus/ttx/ack/v1" || tmsID || txID || SHA-256(raw))` instead. Each variable field is prefixed with its 4-byte big-endian length. The ack is also bound to one TMS and one transaction. The peer cannot choose these 32 bytes, so the peer cannot make them parse as a command with a creator. `CollectEndorsementsView.distributeTxToParty` verifies the same digest.

As a second layer, the transaction decoder refuses a nonce longer than `maxNonceSize` (64 bytes; honest nonces are 24). The nonce is the field that carries the command, so the cap blocks the known layouts before the ack.

This is a wire-format change. A node that signs or verifies the raw bytes does not interoperate with a node that signs or verifies the digest. There is no fallback to the old format. Upgrade all nodes of a network together.

Rules for new code that signs with the node identity:

- Never sign bytes that a peer chose. Sign a digest under a label of its own.
- A label ends the protocol-confusion class only if no other protocol signs with the same key over the same bytes.

Operators who cannot upgrade yet must keep the remote view API (`fsc.view.remote`) unreachable by counterparties, or require client certificates from an operator-only CA.
