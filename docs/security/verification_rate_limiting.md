# Per-Peer Failure-Weighted Verification Rate Limiting

This document describes the node-wide, anonymity-preserving, per-peer failure-weighted rate limiter that protects token endorsement ingress against CPU denial-of-service amplification during expensive cold signature verification (such as anonymous credential verifiers: `idemix`, `idemixnym`, and post-quantum anonymous credential schemes like `pqidemix`).

## Threat Model

Anonymous credential verifiers perform expensive zero-knowledge proof verification on cold `Verify` calls (for example, ~1.7 ms for post-quantum anonymous credential presentations). Without ingress rate limiting, an attacker can mint a throwaway ephemeral keypair, produce a valid ephemeral signature, and attach a crafted presentation that passes cheap structural/header checks to force full ZK proof verification — even replaying an existing unspent UTXO's `nymEID` to pass UTXO-existence pre-filters (~4× CPU DoS amplification).

A small stream of crafted invalid spend requests from one or more peers could saturate verifier CPU and starve honest transactions.

## Anonymity-Preserving Keying

Rate-limiting buckets are keyed **exclusively by the remote peer's authenticated transport identity** (`ctx.Session().Info().Caller.UniqueID()`), **never** by token-level pseudonyms such as `nymEID`, transaction anchors, or UTXO IDs:

- **No correlation**: Token pseudonyms are never stored in bucket maps, logs, or metrics.
- **No victim lockout**: Replaying an honest user's unspent UTXO `nymEID` charges the attacking peer's bucket, never the honest user's UTXO or identity.
- **Node-wide CPU isolation**: Buckets are shared across endorsement protocols (`fsc_endorser`, `evm_endorser`) and across all TMSs on the node, so a peer cannot multiply its CPU budget across TMSs.

## Algorithm: Pessimistic Reserve with Refund on Success

The limiter (`token/services/network/common/ratelimit`) uses a per-peer token bucket with **pessimistic reservation and refund on success**:

1. **Admission (`Allow`)**: Before reading/verifying the request, the limiter reserves `failureWeight` tokens upfront from the peer's bucket. If `tokens < failureWeight`, the request is rejected immediately with `ratelimit.ErrRateLimited` before entering `UnmarshallAndVerifyWithMetadata`.
2. **Completion (`done(penalize)`)**:
   - **Valid request or non-adversarial error (`penalize == false`)**: Immediately refunds `failureWeight - baseCost` tokens (capped at `burst`), releasing concurrency capacity before DB persistence or endorsement signing.
   - **Cryptographic / request validation failure (`penalize == true`)**: Retains the full `failureWeight` deduction and increments `panurus_services_network_common_ratelimit_penalties_total`.

### Why Pessimistic Reservation?

- **Defeats concurrent wave attacks**: An attacker firing hundreds of concurrent invalid requests can never exceed `burst / failureWeight` in-flight verifications, and sustained invalid verifications are strictly capped at `rate / failureWeight` requests/sec regardless of concurrency.
- **Does not throttle honest gateway peers**: With the default `baseCost: 0` and `burst: 1000, failureWeight: 20`, an honest shared-wallet or gateway peer can hold up to 50 concurrent in-flight verifications and immediately refunds every valid verification upon completion.
- **Accurate failure classification**: Transient ledger/RPC read failures, context cancellation/deadlines, `ErrAlreadyProcessed`, stale local public parameters, and local node infrastructure errors are **refunded** and never penalize honest peers.
- **Bounded memory & debt-preserving eviction**: Buckets are allocated lazily and swept without background goroutines. `idleTimeout` is normalized to at least `burst / rate` (capped at 1h) so a depleted peer cannot pause to reset its bucket. Under `maxBuckets` pressure, non-throttled buckets are evicted before throttled buckets (LRU within each tier).

## Configuration

Configured node-wide under `token.validation.rateLimit` (enabled by default):

```yaml
token:
  validation:
    rateLimit:
      enabled: true         # set false to disable
      rate: 100             # tokens/sec refilled per peer
      burst: 1000           # max token capacity per peer (burst/failureWeight = concurrent slots)
      baseCost: 0           # net tokens retained on valid requests (0 = pure failure-weighted)
      failureWeight: 20     # tokens reserved upfront and retained on validation failure
      maxBuckets: 4096      # max live peer buckets in memory
      idleTimeout: 5m       # idle eviction threshold (raised to >= burst/rate, max 1h)
```

Explicitly configured invalid values (negative or zero where positive is required, negative `baseCost`, `NaN`/`Inf`, or non-positive/unparseable `idleTimeout`) fail fast at startup.

## Coverage & Scope

- **Protected**:
  - Fabric & Chaguar (FabricX) FSC endorsement responder (`token/services/network/fabric/endorsement/fsc/responder.go`, component `fsc_endorser`).
  - EVM endorsement responder (`x/token/services/network/evm/endorsement/responder.go`, component `evm_endorser`).
- **Out of scope**:
  - Fabric Token Chaincode (`token/services/network/fabric/tcc/tcc.go`): runs inside Fabric's chaincode shim without peer TLS identities, and stateful in-memory rate limiting in chaincode is consensus-sensitive.

## Metrics

Process-wide Prometheus metrics (no `peer_id` or `nymEID` labels):

- `panurus_services_network_common_ratelimit_denied_total{component}`
- `panurus_services_network_common_ratelimit_penalties_total{component}`
- `panurus_services_network_common_ratelimit_buckets_active`

See [Metrics Reference](../development/metrics.md#endorsement-verification-rate-limiting) for details.
