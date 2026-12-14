# Network Service - Ethereum Deployment Runbook

How to stand up a TMS on an EVM chain with the Ethereum network driver
([`x/token/services/network/evm`](../../x/token/services/network/evm)), and how to change its public
parameters afterwards. The driver implements Approach 2 from the
[Ethereum implementation guide](./network-ethereum.md): the chain stores state and checks an endorser
quorum, and correctness is established off-chain by FSC endorsers.

This is the procedure the integration topology automates in
[`integration/nwo/token/evm`](../../integration/nwo/token/evm). If you change one, change the other:
the test network deliberately deploys through the same forge script an operator runs, so that the
two cannot drift apart.

## What gets deployed

Three contracts, in this order.

| Contract | Scope | Purpose |
| --- | --- | --- |
| `EndorsementVerifier` | one per endorser set | Holds the endorser addresses and the threshold; a pure signature checker. |
| `TokenState` (implementation) | one per chain | The shared logic every TMS delegatecalls. Locked in its own constructor, so it can never hold state itself. |
| `TokenStateFactory` | one per implementation | Clones the implementation and initializes the clone in one transaction. |
| `TokenState` (clone) | **one per TMS** | The TMS's actual state: tokens, spent markers, public parameters, processed anchors. |

The per-TMS clone is the address nodes are configured with. An `EndorsementVerifier` and a
`TokenState` implementation can be shared by several TMSs on the same chain; the clone never is.

## Before you start

- A JSON-RPC endpoint and its chain id.
- [Foundry](https://book.getfoundry.sh/) (`forge`), and the vendored `forge-std` submodule fetched
  once with `git submodule update --init` (see [the contracts README](../../x/token/services/network/evm/contracts/README.md)).
- A funded deployer account. It pays for the deployment only; it holds no authority afterwards.
- The endorser set: one secp256k1 key per endorsing node, and the threshold. Both are seeded in the
  `EndorsementVerifier` at construction and can later be rotated only with a quorum of the current
  endorsers (see [Rotating endorsers](#rotating-endorsers)).
- The initial public parameters (`pp0`) for the token driver you are using, as produced by
  `tokengen`.

> **Compile for `paris`, not `shanghai`, on chains without PUSH0.** Besu's development network is one
> of them: a `shanghai` build reverts every contract creation with no useful message. The project's
> `foundry.toml` already pins `evm_version = "paris"`.

## Step 1 - Choose the endorser set and threshold

Each endorsing FSC node needs a secp256k1 key. The address derived from it goes into the
`EndorsementVerifier`; the key stays on that node and signs EIP-712 endorsements.

The threshold must be between 1 and the size of the set. It is enforced in three places that must
agree, or transactions fail at whichever one is strictest:

- the `EndorsementVerifier`, which rejects a quorum below it on chain;
- `endorsement.threshold` in each node's configuration, which is how many signatures the initiator
  collects before it stops asking;
- the endorser bindings, since a node can only route a request to an endorser it has an FSC identity
  for.

## Step 2 - Deploy the contracts

The deploy script takes its inputs from the environment so that CI and NWO can drive it:

```bash
cd x/token/services/network/evm/contracts

export EVM_ENDORSERS=0xAAA...,0xBBB...,0xCCC...   # endorser addresses, comma separated
export EVM_THRESHOLD=2                            # signatures required
export EVM_PP0=0x$(xxd -p pp0.bin | tr -d '\n')   # initial public parameters, 0x-prefixed hex
export EVM_GRAPH_HIDING=false                     # true for a graph-hiding token driver
export EVM_ADMIN=0xADM...                         # optional: admin of the clone (default: none)

forge script script/Deploy.s.sol:Deploy \
  --rpc-url "$RPC_URL" --broadcast --json \
  --private-key "$DEPLOYER_KEY"
```

The script creates the verifier and the implementation, then creates the per-TMS clone **through the
factory**, which clones and initializes in a single transaction. It then reads the clone's state back
and fails if the verifier, public-parameters hash, version or graph-hiding mode is not what it asked
for.

Both halves matter. `initialize` is deliberately unguarded - the implementation is locked in its
constructor, so only a fresh clone can be seeded - which means a clone created in one transaction and
initialized in the next is, in between, a live contract anybody can seed with their own verifier and
endorser set. The honest deployer's `initialize` then reverts, and a deployer that does not check
records an address whose endorser set belongs to someone else. `TokenStateFactory` removes that window
rather than narrowing it. On a permissioned chain the risk is low but not zero; the factory costs one
extra contract deployment, so there is no reason to run without it.

Record the `TokenState clone` address from the output. That is the TMS's contract.

`graphHiding` is fixed for the life of the clone and must match `GraphHiding()` of the public
parameters you deploy with: graph-revealing drivers (fabtoken, zkatdlog) spend content-bound markers
and delete the spent token, graph-hiding drivers spend serial numbers and never delete. A mismatch is
not detected at deploy time - it surfaces as every spend failing. The integration NWO reads the flag
from the public parameters for you.

### The admin

`EVM_ADMIN` is opt-in. When set, it gets `DEFAULT_ADMIN_ROLE`, `PAUSER_ROLE` and `RESCUER_ROLE` on the
clone: it can stop state changes and return assets sent to the clone by mistake, nothing more. Use a
multisig or a key held apart from every endorser key, not the deployer's hot key. The admin can hand
each role to a separate account with `grantRole` and drop its own with `renounceRole`.

Left unset, the clone has no admin: it cannot be paused, and assets sent to it by mistake stay there.
The endorser set has no admin either way; it changes only with a quorum of the current endorsers.

See [Administration](#administration) for what each role does.

## Step 3 - Configure the nodes

Each FSC node gets an `evm` network block in its token configuration. The full schema is in
[`config.go`](../../x/token/services/network/evm/config.go); the parts that matter for bootstrap:

```yaml
evm:
  endpoint: http://besu:8545
  chainID: 1337
  contracts:
    tokenState: "0x...."           # the clone from step 2
    endorsementVerifier: "0x...."  # optional; the clone holds the authoritative reference
  endorsement:
    threshold: 2
    endorsers:                     # every endorser, on every node
      - address: "0xAAA..."
        fscIdentity: endorser-1
      - address: "0xBBB..."
        fscIdentity: endorser-2
    allowlist:                      # FSC identities allowed to request ordinary approvals - required, see below
      - endorser-1
      - endorser-2
      - initiator-1
    setupAllowlist:                 # optional, fail-closed: identities allowed to request public-parameters updates (KindSetup)
      - operator-1
  endorser:                        # only on an endorsing node
    enabled: true
    keystore: /path/to/endorser.key
    address: "0xAAA..."
  submitter:                       # only on a node that broadcasts
    keystore: /path/to/submitter.key
    address: "0xSUB..."
  gas:
    strategy: estimate             # estimate (default) | fixed
    multiplier: 1.2                # default 1.2
    maxGasLimit: 0                 # optional hard ceiling on gas limit (0 = uncapped)
    maxFeePerGasCap: ""            # optional wei cap (decimal or 0x hex) on EIP-1559 maxFeePerGas
    maxPriorityFeePerGasCap: ""    # optional wei cap (decimal or 0x hex) on EIP-1559 maxPriorityFeePerGas
  finality:
    blockTag: finalized            # finalized (default) | safe | latest
    timeout: 20m                   # default 20m; must be >= 13m when blockTag is finalized
    pollInterval: 2s               # default 2s
    conflictGrace: 30s             # default 30s, clamped to timeout; see below
    fromBlock: 0                   # default 0 (search from genesis); set to the deploy block on an older chain
```

Four things are easy to get wrong here:

- **Every node needs the full `endorsers` list**, not just the endorsers. It is how a requesting node
  routes to them and how it checks that a returned signature came from someone entitled to give it.
- **`allowlist` and `setupAllowlist` are separate and fail-closed.** There is no fallback to "the
  TMS network's nodes" — an endorsing node (`endorser.enabled: true`) with an empty `allowlist`
  fails at startup rather than accepting requests from anyone. `setupAllowlist` governs
  public-parameters updates (`KindSetup`) independently and **never** falls back to `allowlist`: if
  `setupAllowlist` is empty, the endorser refuses all `KindSetup` requests.
- **Private keys are loaded on demand and zeroed after each signature.** Both endorser and submitter
  keystores are validated at startup, then read on demand per signing operation and zeroed
  immediately afterwards so private key material does not linger in memory.
- **`fscIdentity` is resolved to an identity, and the allowlist is compared against the identity a
  session authenticated with**, not against the name. A name that the identity provider cannot resolve
  produces requests that are refused as unauthorised.
- **Every broadcasting node needs its own funded account.** Ethereum nonces are per account and each
  node's driver tracks its own count locally, so two nodes sharing a submitter address hand out the
  same nonce and whichever sends second is rejected with `nonce too low`. It stays hidden for as long
  as only one of them happens to be broadcasting, so it will not show up in a smoke test. The same
  applies to any out-of-band spending from a node's account: whoever submits the endorsed setup delta
  for a parameters update should use a separate account.
- **Several TMS on one node may share a submitter key.** The driver keeps one nonce sequence per
  account and chain for the whole node, so TMS that broadcast from the same account take their nonces
  from it in turn. The limit above is about separate processes, which cannot see each other's
  sequence.
- **A node without a `submitter` key can still endorse and read**; it simply cannot broadcast. That
  fails on the first `Broadcast`, not at startup, which is intentional - it is actionable there.
- **An endorsing node's `endorser.address` must also appear in `endorsement.endorsers`.** `Validate`
  checks this at startup: a mismatch (a typo, or an address updated in one block but not the other) used
  to start cleanly and sign endorsements no registry recognised - discarded, silently, as an unrecognised
  signer, with no error beyond a debug log and no visible symptom short of that node's signatures never
  counting toward a quorum.
- **`conflictGrace` is not a tuning knob to raise for safety.** It bounds how long the recovery sweep
  waits, after first observing that a transaction's input is already spent on chain, before recording
  it as `Invalid` (see "Condemning on evidence" in
  [network-ethereum.md](./network-ethereum.md)). A value above `finality.timeout` is not rejected, but
  the sweep clamps it to the timeout.

## Step 4 - Verify the deployment

Before running traffic, confirm the chain agrees with the configuration:

```bash
cast call "$TOKEN_STATE" "getPublicParamsVersion()(uint64)"  --rpc-url "$RPC_URL"  # 0
cast call "$TOKEN_STATE" "getPublicParamsHash()(bytes32)"    --rpc-url "$RPC_URL"  # sha256(pp0)
cast call "$TOKEN_STATE" "endorsementVerifier()(address)"    --rpc-url "$RPC_URL"
cast call "$TOKEN_STATE" "graphHiding()(bool)"               --rpc-url "$RPC_URL"
```

`getPublicParamsHash` is SHA-256 of the parameter bytes, not keccak.

## Updating public parameters

**There is no administrative setter.** After `initialize`, the only thing that changes public
parameters is an endorsed setup delta: a delta with `isSetup` set, carrying the new
parameters and nothing else - no spends, no outputs, no metadata - signed by the same endorser quorum
that authorises a transfer. The contract stores the parameters, increments the version, and emits
`PublicParametersUpdated`.

That is the same authority a transfer needs, deliberately. An operator with a setter could rewrite the
issuer set unilaterally; this way parameters change only with endorser agreement.

**Endorser agreement is not authorization.** An endorser signs a setup delta only if one of the
*current* issuers authorized it. The allowlist decides who may ask, not who may change the parameters.
Without this check, any allowlisted node could name itself issuer and auditor
([GHSA-prr5-fq6p-qq7x](https://github.com/LFDT-Panurus/panurus/security/advisories/GHSA-prr5-fq6p-qq7x)).

The rule, enforced by each endorser (`SetupDeltaFactory`):

- **First setup** (the contract holds no parameters, `EVM_PP0` empty): no authorization. Any allowlisted
  requester may set the first parameters, so deploy and set them before you open the allowlist.
- **Any later update**: the request carries the signature of one of the issuers that the parameters *on
  chain* declare, over the message `label || domainSeparator || currentVersion || SHA-256(current) || SHA-256(new)`.
  The endorser refuses if the signer is not one of those issuers, if the signature does not verify, if
  the new parameters equal the current ones, or if it cannot resolve the issuer verifiers. The message
  binds the chain and the `TokenState`, the current parameters and their version, so an authorization
  cannot be replayed on another contract, after the parameters changed, or after a return to the same
  bytes (A to B to A).
- **No issuers, no update.** Parameters that declare no issuers (the open policy) cannot be replaced
  over this path. This is the same rule as the Fabric FSC responder.

The procedure:

1. Produce the new parameters with `tokengen`.
2. Run the setup on a node that holds the key of a current issuer (`SetupPublicParams`). The node reads
   the chain's current parameters, signs the message with that key, and sends the signature with the
   request. A node that holds no issuer key cannot start a rotation.
   The node picks the issuer from its *own* TMS's parameters, so run it after `pp.Watcher` has caught up
   with the chain. If the chain has since dropped that issuer, the endorsers refuse with "signer is not a
   current issuer"; retry once the node has reloaded.
3. Collect a quorum of endorsements over the setup delta. The delta asserts the parameters it
   supersedes, so it must be built against the *current* version - if another update lands first, it
   is stale and reverts with `StalePublicParams`, and the authorization no longer verifies.
4. Submit it through a funded account and wait for the receipt. A revert here is much easier to read
   than the timeouts it otherwise causes on every node afterwards.

[`nwo.SetupUpdater`](../../x/token/services/network/evm/nwo/setup.go) builds and signs the delta
directly for a test harness that holds every endorser key. It bypasses the endorsers' checks, so never
use it as a model for production. In production the signatures come from the endorsers themselves.

The contract is unchanged: it still accepts any delta signed by the quorum. The check lives in the
endorsers, so every endorser in the quorum must run a version that has it. While a quorum mixes old
and new endorsers, an old endorser still signs unauthorized updates; upgrade all of them. A quorum that is willing
to sign an unauthorized update can still rewrite the parameters. Alert on every `PublicParametersUpdated`
event of the `TokenState` contract. On-chain role gating is tracked in
[#2669](https://github.com/LFDT-Panurus/panurus/issues/2669).

Nodes pick the change up on their own. Each one polls the contract's version counter (`pp.Watcher`,
once a second by default), and on a change reads the new parameters, reloads its TMS and stores them.
There is nothing local to trigger off, since the update was somebody else's transaction.

Two consequences worth knowing before you debug one of them:

- **A node that logs `public parameters updated to version N` has reloaded.** Updating a TMS *evicts*
  the cached management service so the next caller builds a new one, so anything still holding the old
  service keeps the old parameters. If requests are rejected against parameters a node has already
  logged as updated, that is the shape of the bug.
- **An update that authorises a new issuer takes effect per node, as each notices.** Until every node
  in the endorsement path has, a request from the new issuer can be endorsed by some and rejected by
  others.

Recovery for transactions left `Pending` across a restart is not configured under `evm` at all: settings
load from `services.network.recovery`, the shared, network-agnostic key every driver reads (the Fabric and
Chaguar drivers read the same key), with the SDK's defaults (enabled, 30s TTL, 5s scan interval) applying
when a TMS sets none. This key was formerly `services.network.fabric.recovery`, which is no longer read.
See "Transaction recovery
across restarts" in the [implementation guide](./network-ethereum.md#transaction-recovery-across-restarts)
for what it does.

## Administration

The admin roles act directly on the clone; nothing goes through the driver. With `cast`:

```bash
# Emergency stop: every applyStateDelta reverts with EnforcedPause until unpause.
cast send "$TOKEN_STATE" "pause()" --rpc-url "$RPC_URL" --private-key "$PAUSER_KEY"
cast send "$TOKEN_STATE" "unpause()" --rpc-url "$RPC_URL" --private-key "$PAUSER_KEY"

# Return 500 units of an ERC-20 someone sent to the clone by mistake, or forced-in ETH.
cast send "$TOKEN_STATE" "rescueERC20(address,address,uint256)" "$ERC20" "$OWNER" 500 \
  --rpc-url "$RPC_URL" --private-key "$RESCUER_KEY"
cast send "$TOKEN_STATE" "rescueETH(address,uint256)" "$OWNER" "$(cast balance "$TOKEN_STATE" --rpc-url "$RPC_URL")" \
  --rpc-url "$RPC_URL" --private-key "$RESCUER_KEY"
```

A pause stops state changes only. Queries keep working, and a delta endorsed before or during the pause
can still be submitted after `unpause`, unless the public parameters moved in between.

### Rotating endorsers

A compromised or retired endorser key is rotated out with `updateEndorsers`, approved by a quorum of the
**current** set. No admin can do it alone: TokenState accepts whatever the verifier's quorum signs, so
naming the endorsers is the same power as moving every token, and it stays with the quorum.

Each approving endorser signs the EIP-712 message below with its key. The nonce is the verifier's
`getRotationNonce()`, so an approval works once. Anyone can then submit the signatures:

```bash
NONCE=$(cast call "$VERIFIER" "getRotationNonce()(uint256)" --rpc-url "$RPC_URL")
cat > rotation.json <<JSON
{"types":{"EIP712Domain":[{"name":"name","type":"string"},{"name":"version","type":"string"},
  {"name":"chainId","type":"uint256"},{"name":"verifyingContract","type":"address"}],
  "EndorserSetUpdate":[{"name":"endorsers","type":"address[]"},{"name":"threshold","type":"uint256"},
  {"name":"nonce","type":"uint256"}]},
 "primaryType":"EndorserSetUpdate",
 "domain":{"name":"Panurus","version":"1","chainId":$CHAIN_ID,"verifyingContract":"$VERIFIER"},
 "message":{"endorsers":["0xAAA...","0xCCC...","0xDDD..."],"threshold":"2","nonce":"$NONCE"}}
JSON
SIG_A=$(cast wallet sign --data --from-file rotation.json --private-key "$ENDORSER_A_KEY")
SIG_C=$(cast wallet sign --data --from-file rotation.json --private-key "$ENDORSER_C_KEY")
cast send "$VERIFIER" "updateEndorsers(address[],uint256,bytes[])" \
  "[0xAAA...,0xCCC...,0xDDD...]" 2 "[$SIG_A,$SIG_C]" --rpc-url "$RPC_URL" --private-key "$ANY_KEY"
```

`endorserSetUpdateDigest(endorsers, threshold)` on the verifier returns the digest to sign, for signers
that take a raw digest. A rotation takes effect from the next block for every clone using the verifier. Deltas signed by a
removed endorser stop verifying, including any already in flight, which revert with
`UnauthorizedSigner`. Update each node's `endorsement.endorsers` and `endorsement.threshold` to the
new set and restart it: a node checks its configuration against the verifier at startup and refuses
to connect on a mismatch.

## Bootstrapping the test network

Four suites exercise this runbook, against two different backends:

- `make integration-tests-evm` (zkatdlog) and `make integration-tests-evm-fabtoken` (fabtoken) run the
  shared fungible suite against a plain Besu node. They need `besu-docker-images`, docker and forge, and
  need no `FAB_BINS`.
- `make integration-tests-evm-gateway` and `make integration-tests-evm-gateway-fabtoken` run the same
  suite against a fabric-x-evm gateway instead, which need `chaguar-evm-docker-images`. The gateway
  exposes its own pending/in-progress/committed lifecycle as a faster finality signal (see "How finality
  resolves" in the [implementation guide](./network-ethereum.md#how-finality-resolves)); the driver is
  built and accepted against the plain-node path first, so run those suites too when changing anything
  finality-related.

All four pull their respective docker image if it is missing.

The topology performs this runbook: boots the node, runs the deploy script above, generates an endorser
key per endorsing node plus a funded submitter, and writes each node the configuration from step 3.
The rendered configuration is parsed back by the driver's own `LoadConfig` in a test, so a harness
that writes something the driver cannot read fails there rather than halfway through a suite.

### Port conflicts

The suites allocate from a fixed range: 7100 for the zkatdlog suite and 7200 for fabtoken, a hundred
ports each. If something on the machine already holds one of those, a node fails to bind and the run
dies early with an error that says nothing about the driver.

They used to start at 7000, which macOS binds to AirPlay Receiver by default, so every Mac hit it.
The range now skips 7000 for that reason. If you hit a conflict anyway, find the holder with
`lsof -nP -iTCP:7100 -sTCP:LISTEN` (or `ss -ltnp` on Linux) and either stop it or move the suite
range in `integration/ports.go`.

A container left over from an interrupted run holds its published port too. `docker ps -a | grep besu`
finds it; the suites remove a stale container by name on startup, but only the one they are about to
create.

## See Also

- [Ethereum implementation guide](./network-ethereum.md) - the two approaches and why this one
- [Ethereum Driver Internals](./network-ethereum-internals.md) - derivations, invariants and traps for implementers
- [Network Service](./network.md) - the driver interface being implemented
- [Contracts README](../../x/token/services/network/evm/contracts/README.md) - building and testing the contracts
